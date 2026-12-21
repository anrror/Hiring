import { newId } from './db.js';
import { HttpError, auditLog, nowIsoString } from './services.js';
import { listSessions } from './services.js';

function canManage(user) {
  return ['admin', 'recruiter'].includes(user.role);
}

function requireManage(user) {
  if (!canManage(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以管理 Offer。');
}

function offerRow(db, user, offerId) {
  const row = db
    .prepare(
      `SELECT o.*, c.name AS candidate_name, c.email AS candidate_email, j.title AS job_title, a.stage AS application_stage
       FROM offers o
       JOIN applications a ON a.id = o.application_id
       JOIN candidates c ON c.id = a.candidate_id
       JOIN jobs j ON j.id = o.job_id
       WHERE o.id = ? AND o.tenant_id = ?`,
    )
    .get(offerId, user.tenant_id);
  if (!row) throw new HttpError(404, 'OFFER_NOT_FOUND', 'Offer 不存在。');
  return row;
}

function offerPublic(row) {
  return {
    id: row.id,
    application_id: row.application_id,
    job_id: row.job_id,
    candidate_name: row.candidate_name,
    candidate_email: row.candidate_email,
    job_title: row.job_title,
    title: row.title,
    base_salary: row.base_salary,
    bonus: row.bonus,
    equity: row.equity,
    start_date: row.start_date,
    status: row.status,
    note: row.note,
    approved_by: row.approved_by,
    approved_at: row.approved_at,
    sent_at: row.sent_at,
    responded_at: row.responded_at,
    created_at: row.created_at,
    updated_at: row.updated_at,
  };
}

export function listOffers(db, user, { jobId } = {}) {
  if (!['admin', 'recruiter', 'auditor'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能查看 Offer。');
  }
  const rows = db
    .prepare(
      `SELECT o.*, c.name AS candidate_name, c.email AS candidate_email, j.title AS job_title
       FROM offers o
       JOIN applications a ON a.id = o.application_id
       JOIN candidates c ON c.id = a.candidate_id
       JOIN jobs j ON j.id = o.job_id
       WHERE o.tenant_id = ? ${jobId ? 'AND o.job_id = ?' : ''}
       ORDER BY o.created_at DESC`,
    )
    .all(user.tenant_id, ...(jobId ? [jobId] : []));
  return rows.map(offerPublic);
}

export function getOffer(db, user, offerId) {
  if (!['admin', 'recruiter', 'auditor'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能查看 Offer。');
  }
  return offerPublic(offerRow(db, user, offerId));
}

export function createOffer(db, user, input) {
  requireManage(user);
  const application = db
    .prepare(
      `SELECT a.*, j.title AS job_title, c.name AS candidate_name
       FROM applications a JOIN jobs j ON j.id = a.job_id JOIN candidates c ON c.id = a.candidate_id
       WHERE a.id = ? AND a.tenant_id = ?`,
    )
    .get(String(input.application_id || ''), user.tenant_id);
  if (!application) throw new HttpError(400, 'VALIDATION', '候选人申请不存在。');
  if (application.stage === 'rejected') throw new HttpError(409, 'INVALID_STATE', '已淘汰的申请不能创建 Offer。');
  const existing = db
    .prepare("SELECT id FROM offers WHERE application_id = ? AND status IN ('draft','pending_approval','approved','sent','accepted')")
    .get(application.id);
  if (existing) throw new HttpError(409, 'OFFER_EXISTS', '该申请已有进行中的 Offer。');
  const title = String(input.title || application.job_title || '').trim();
  if (!title) throw new HttpError(400, 'VALIDATION', 'Offer 职位名称必填。');
  const id = newId('offer');
  const timestamp = nowIsoString();
  db.prepare(
    `INSERT INTO offers (id, tenant_id, application_id, job_id, title, base_salary, bonus, equity, start_date, status, note, created_by, created_at, updated_at)
     VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
  ).run(
    id,
    user.tenant_id,
    application.id,
    application.job_id,
    title,
    Number.isFinite(Number(input.base_salary)) ? Number(input.base_salary) : null,
    Number.isFinite(Number(input.bonus)) ? Number(input.bonus) : null,
    input.equity ? String(input.equity).slice(0, 120) : null,
    input.start_date || null,
    'draft',
    input.note ? String(input.note).slice(0, 2000) : null,
    user.id,
    timestamp,
    timestamp,
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'offer.created',
    entityType: 'offer',
    entityId: id,
    metadata: { application_id: application.id, job_id: application.job_id },
  });
  return getOffer(db, user, id);
}

export function updateOffer(db, user, offerId, input) {
  requireManage(user);
  const row = offerRow(db, user, offerId);
  if (!['draft', 'pending_approval'].includes(row.status)) {
    throw new HttpError(409, 'OFFER_LOCKED', '当前 Offer 状态不能修改；仅草稿/待审批可编辑。');
  }
  const fields = [];
  const values = [];
  for (const [field, value] of [
    ['title', input.title === undefined ? undefined : String(input.title).slice(0, 160)],
    ['base_salary', input.base_salary === undefined ? undefined : Number(input.base_salary)],
    ['bonus', input.bonus === undefined ? undefined : Number(input.bonus)],
    ['equity', input.equity === undefined ? undefined : String(input.equity).slice(0, 120)],
    ['start_date', input.start_date === undefined ? undefined : input.start_date],
    ['note', input.note === undefined ? undefined : String(input.note).slice(0, 2000)],
  ]) {
    if (value !== undefined) {
      fields.push(`${field} = ?`);
      values.push(value);
    }
  }
  if (!fields.length) throw new HttpError(400, 'VALIDATION', '没有可更新的字段。');
  db.prepare(`UPDATE offers SET ${fields.join(', ')}, updated_at = ? WHERE id = ? AND tenant_id = ?`).run(
    ...values,
    nowIsoString(),
    offerId,
    user.tenant_id,
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'offer.updated',
    entityType: 'offer',
    entityId: offerId,
  });
  return getOffer(db, user, offerId);
}

export function transitionOffer(db, user, offerId, action, input = {}) {
  requireManage(user);
  const row = offerRow(db, user, offerId);
  const timestamp = nowIsoString();
  const allow = {
    submit: { from: ['draft'], to: 'pending_approval' },
    approve: { from: ['pending_approval'], to: 'approved' },
    send: { from: ['approved'], to: 'sent' },
    accept: { from: ['sent'], to: 'accepted' },
    withdraw: { from: ['draft', 'pending_approval', 'approved', 'sent'], to: 'withdrawn' },
    decline: { from: ['sent'], to: 'declined' },
  }[action];
  if (!allow) throw new HttpError(400, 'VALIDATION', '未知 Offer 动作。');
  if (!allow.from.includes(row.status)) {
    throw new HttpError(409, 'INVALID_STATE', `当前 Offer 状态 ${row.status} 不能执行 ${action}。`);
  }
  const extra = [];
  const values = [];
  if (action === 'approve') {
    extra.push('approved_by = ?', 'approved_at = ?');
    values.push(user.id, timestamp);
  }
  if (action === 'send') {
    extra.push('sent_at = ?');
    values.push(timestamp);
  }
  if (action === 'accept' || action === 'decline') {
    extra.push('responded_at = ?');
    values.push(timestamp);
  }
  db.prepare(
    `UPDATE offers SET status = ?${extra.length ? `, ${extra.join(', ')}` : ''}, updated_at = ? WHERE id = ? AND tenant_id = ?`,
  ).run(allow.to, ...values, timestamp, offerId, user.tenant_id);
  if (action === 'accept' || action === 'decline') {
    db.prepare("UPDATE applications SET stage = ?, updated_at = ? WHERE id = ? AND tenant_id = ?").run(
      action === 'accept' ? 'hired' : 'rejected',
      timestamp,
      row.application_id,
      user.tenant_id,
    );
  }
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: `offer.${action}`,
    entityType: 'offer',
    entityId: offerId,
    metadata: { from: row.status, to: allow.to, note: input.note ? String(input.note).slice(0, 500) : null },
  });
  return getOffer(db, user, offerId);
}

// ---- Interview scheduling ----
function canSchedule(user) {
  return ['admin', 'recruiter'].includes(user.role);
}

export function listInterviewProposals(db, user) {
  if (!['admin', 'recruiter', 'interviewer'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能查看面试安排。');
  }
  const rows =
    user.role === 'interviewer'
      ? db
          .prepare(
            `SELECT p.*, c.name AS candidate_name, j.title AS job_title, u.name AS interviewer_name
             FROM interview_proposals p
             JOIN applications a ON a.id = p.application_id
             JOIN candidates c ON c.id = a.candidate_id
             JOIN jobs j ON j.id = a.job_id
             JOIN users u ON u.id = p.interviewer_id
             WHERE p.tenant_id = ? AND p.interviewer_id = ? ORDER BY p.proposed_at ASC`,
          )
          .all(user.tenant_id, user.id)
      : db
          .prepare(
            `SELECT p.*, c.name AS candidate_name, j.title AS job_title, u.name AS interviewer_name
             FROM interview_proposals p
             JOIN applications a ON a.id = p.application_id
             JOIN candidates c ON c.id = a.candidate_id
             JOIN jobs j ON j.id = a.job_id
             JOIN users u ON u.id = p.interviewer_id
             WHERE p.tenant_id = ? ORDER BY p.proposed_at ASC`,
          )
          .all(user.tenant_id);
  return rows.map((row) => ({
    id: row.id,
    application_id: row.application_id,
    session_id: row.session_id,
    candidate_name: row.candidate_name,
    job_title: row.job_title,
    interviewer_id: row.interviewer_id,
    interviewer_name: row.interviewer_name,
    proposed_at: row.proposed_at,
    duration_minutes: row.duration_minutes,
    status: row.status,
  }));
}

export function proposeInterview(db, user, input) {
  if (!canSchedule(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以安排面试。');
  const application = db
    .prepare('SELECT a.*, j.title AS job_title FROM applications a JOIN jobs j ON j.id = a.job_id WHERE a.id = ? AND a.tenant_id = ?')
    .get(String(input.application_id || ''), user.tenant_id);
  if (!application) throw new HttpError(400, 'VALIDATION', '申请不存在。');
  const interviewer = db
    .prepare("SELECT id FROM users WHERE id = ? AND tenant_id = ? AND active = 1 AND role IN ('admin','recruiter','interviewer')")
    .get(String(input.interviewer_id || ''), user.tenant_id);
  if (!interviewer) throw new HttpError(400, 'VALIDATION', '面试官必须是本租户有效用户。');
  const proposedAt = String(input.proposed_at || '').trim();
  if (!proposedAt || Number.isNaN(new Date(proposedAt).getTime())) {
    throw new HttpError(400, 'VALIDATION', '面试时间格式不正确。');
  }
  const id = newId('proposal');
  const timestamp = nowIsoString();
  db.prepare(
    'INSERT INTO interview_proposals (id, tenant_id, application_id, interviewer_id, proposed_at, duration_minutes, status, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)',
  ).run(
    id,
    user.tenant_id,
    application.id,
    interviewer.id,
    new Date(proposedAt).toISOString(),
    Number(input.duration_minutes) || 60,
    'proposed',
    user.id,
    timestamp,
    timestamp,
  );
  db.prepare("UPDATE applications SET stage = 'interview', updated_at = ? WHERE id = ? AND stage <> 'hired'").run(timestamp, application.id);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'interview_proposal.created',
    entityType: 'application',
    entityId: application.id,
    metadata: { proposal_id: id, interviewer_id: interviewer.id, proposed_at: proposedAt },
  });
  return listInterviewProposals(db, user).find((row) => row.id === id);
}

/**
 * Confirm a proposal into a real interview session (with candidate consent link).
 * Kept in this module to avoid a circular import at module load time.
 */
export function confirmInterviewProposal(db, config, user, proposalId, createSessionFn) {
  if (!canSchedule(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以确认面试安排。');
  const proposal = db
    .prepare('SELECT * FROM interview_proposals WHERE id = ? AND tenant_id = ?')
    .get(proposalId, user.tenant_id);
  if (!proposal) throw new HttpError(404, 'PROPOSAL_NOT_FOUND', '面试安排不存在。');
  if (proposal.status !== 'proposed') throw new HttpError(409, 'INVALID_STATE', '该安排已确认或已取消。');
  const application = db
    .prepare('SELECT a.*, c.name AS candidate_name, c.email AS candidate_email, j.title AS job_title, j.rubric_id FROM applications a JOIN candidates c ON c.id = a.candidate_id JOIN jobs j ON j.id = a.job_id WHERE a.id = ?')
    .get(proposal.application_id);
  if (!application) throw new HttpError(404, 'APPLICATION_NOT_FOUND', '申请不存在。');
  const rubricId = application.rubric_id || db.prepare('SELECT id FROM rubrics WHERE tenant_id = ? ORDER BY created_at ASC LIMIT 1').get(user.tenant_id)?.id;
  if (!rubricId) throw new HttpError(400, 'RUBRIC_REQUIRED', '请先为职位绑定评分标准或创建 Rubric。');
  const session = createSessionFn(db, config, user, {
    candidate_name: application.candidate_name,
    candidate_email: application.candidate_email || undefined,
    job_title: application.job_title,
    mode: 'video',
    rubric_id: rubricId,
    interviewer_id: proposal.interviewer_id,
    scheduled_at: proposal.proposed_at,
    title: `${application.candidate_name} · ${application.job_title} · 面试`,
  });
  const timestamp = nowIsoString();
  db.prepare("UPDATE interview_proposals SET status = 'confirmed', session_id = ?, updated_at = ? WHERE id = ?").run(
    session.id,
    timestamp,
    proposalId,
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'interview_proposal.confirmed',
    entityType: 'application',
    entityId: application.id,
    metadata: { proposal_id: proposalId, session_id: session.id },
  });
  return { proposal: listInterviewProposals(db, user).find((row) => row.id === proposalId), session_id: session.id, candidate_link: session.candidate_link };
}

export function listSessionsForUser(db, user, filters) {
  return listSessions(db, user, filters);
}
