import { newId } from './db.js';
import { HttpError, auditLog, nowIsoString } from './services.js';
import { recordUsage, subscriptionUsage } from './usage.js';
// Jobs and applications are core recruiting records; usage checks live in usage.js.

function parseJson(value, fallback) {
  try {
    return value ? JSON.parse(value) : fallback;
  } catch {
    return fallback;
  }
}

export const APPLICATION_STAGES = {
  new: '新申请',
  screening: '初筛',
  interview: '面试中',
  offer: 'Offer',
  hired: '已入职',
  rejected: '已淘汰',
};
export const JOB_STATUSES = {
  draft: '草稿',
  recruiting: '招聘中',
  paused: '已暂停',
  closed: '已关闭',
};

function canManageHiring(user) {
  return ['admin', 'recruiter'].includes(user.role);
}

function requireCanManage(user) {
  if (!canManageHiring(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以管理招聘流程。');
}

export function listChannels(db, user) {
  return db
    .prepare('SELECT * FROM channels WHERE tenant_id = ? ORDER BY created_at ASC')
    .all(user.tenant_id)
    .map((channel) => ({
      id: channel.id,
      provider: channel.provider,
      name: channel.name,
      status: channel.status,
      account_ref: channel.account_ref,
      last_sync_at: channel.last_sync_at,
      created_at: channel.created_at,
    }));
}

export function connectChannel(db, user, channelId, input = {}) {
  requireCanManage(user);
  const channel = db.prepare('SELECT * FROM channels WHERE id = ? AND tenant_id = ?').get(channelId, user.tenant_id);
  if (!channel) throw new HttpError(404, 'CHANNEL_NOT_FOUND', '渠道不存在。');
  if (!['career_site', 'wechat'].includes(channel.provider)) {
    throw new HttpError(
      400,
      'CHANNEL_API_REQUIRED',
      '该渠道需要客户企业账号与官方 API/合作；请在 .env 中配置对应供应商凭据并完成商务授权，当前不会伪造连接。',
    );
  }
  db.prepare("UPDATE channels SET status = 'connected', account_ref = ?, last_sync_at = ?, config_json = ? WHERE id = ?").run(
    input.account_ref ? String(input.account_ref).slice(0, 200) : null,
    nowIsoString(),
    JSON.stringify(input.config || {}),
    channelId,
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'channel.connected',
    entityType: 'channel',
    entityId: channelId,
    metadata: { provider: channel.provider },
  });
  return listChannels(db, user);
}

export function listJobs(db, user) {
  const rows = db
    .prepare(
      `SELECT j.*, u.name AS recruiter_name, m.name AS manager_name, r.name AS rubric_name,
              (SELECT COUNT(*) FROM applications a WHERE a.job_id = j.id) AS applications,
              (SELECT COUNT(*) FROM job_postings p WHERE p.job_id = j.id AND p.status = 'published') AS published_channels
       FROM jobs j
       LEFT JOIN users u ON u.id = j.recruiter_id
       LEFT JOIN users m ON m.id = j.hiring_manager_id
       LEFT JOIN rubrics r ON r.id = j.rubric_id
       WHERE j.tenant_id = ? ORDER BY CASE j.status WHEN 'recruiting' THEN 0 WHEN 'draft' THEN 1 ELSE 2 END, j.created_at DESC`,
    )
    .all(user.tenant_id);
  return rows.map((job) => ({
    id: job.id,
    title: job.title,
    dept: job.dept,
    location: job.location,
    headcount: job.headcount,
    salary_min: job.salary_min,
    salary_max: job.salary_max,
    jd: job.jd,
    requirements: parseJson(job.requirements_json, []),
    status: job.status,
    status_label: JOB_STATUSES[job.status] || job.status,
    approval_status: job.approval_status,
    recruiter_name: job.recruiter_name,
    manager_name: job.manager_name,
    rubric_id: job.rubric_id,
    rubric_name: job.rubric_name,
    applications: job.applications,
    published_channels: job.published_channels,
    created_at: job.created_at,
  }));
}

export function getJob(db, user, jobId) {
  const job = listJobs(db, user).find((row) => row.id === jobId);
  if (!job) throw new HttpError(404, 'JOB_NOT_FOUND', '职位不存在。');
  return {
    ...job,
    postings: db
      .prepare('SELECT * FROM job_postings WHERE job_id = ? AND tenant_id = ? ORDER BY created_at ASC')
      .all(jobId, user.tenant_id),
    pipeline: listApplications(db, user, { jobId }),
  };
}

export function createJob(db, user, input) {
  requireCanManage(user);
  const title = String(input.title || '').trim().slice(0, 160);
  if (!title) throw new HttpError(400, 'VALIDATION', '职位名称必填。');
  const headcount = Number(input.headcount || 1);
  if (!Number.isInteger(headcount) || headcount < 1 || headcount > 500) {
    throw new HttpError(400, 'VALIDATION', 'HC 必须是 1–500 的整数。');
  }
  const usage = subscriptionUsage(db, user.tenant_id);
  const limit = usage.jobs.limit;
  if (limit && usage.jobs.active >= limit) {
    throw new HttpError(403, 'PLAN_LIMIT_JOBS', `当前套餐在招职位上限为 ${limit}；请关闭职位或升级套餐。`);
  }
  const rubricId = input.rubric_id ? String(input.rubric_id) : null;
  if (rubricId) {
    const rubric = db.prepare('SELECT id FROM rubrics WHERE id = ? AND tenant_id = ?').get(rubricId, user.tenant_id);
    if (!rubric) throw new HttpError(400, 'VALIDATION', '评分标准不存在。');
  }
  const id = newId('job');
  const timestamp = nowIsoString();
  db.prepare(
    `INSERT INTO jobs (id, tenant_id, title, dept, location, headcount, salary_min, salary_max, jd, requirements_json,
       status, approval_status, hiring_manager_id, recruiter_id, rubric_id, created_by, scheduled_start, created_at, updated_at)
     VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
  ).run(
    id,
    user.tenant_id,
    title,
    input.dept ? String(input.dept).slice(0, 100) : null,
    input.location ? String(input.location).slice(0, 120) : null,
    headcount,
    Number.isFinite(Number(input.salary_min)) ? Number(input.salary_min) : null,
    Number.isFinite(Number(input.salary_max)) ? Number(input.salary_max) : null,
    input.jd ? String(input.jd).slice(0, 5000) : null,
    JSON.stringify(Array.isArray(input.requirements) ? input.requirements.map(String).slice(0, 20) : []),
    'draft',
    'pending_approval',
    input.hiring_manager_id || user.id,
    input.recruiter_id || user.id,
    rubricId,
    user.id,
    input.scheduled_start || null,
    timestamp,
    timestamp,
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'job.created',
    entityType: 'job',
    entityId: id,
    metadata: { title },
  });
  return getJob(db, user, id);
}

export function updateJob(db, user, jobId, input) {
  requireCanManage(user);
  const job = db.prepare('SELECT * FROM jobs WHERE id = ? AND tenant_id = ?').get(jobId, user.tenant_id);
  if (!job) throw new HttpError(404, 'JOB_NOT_FOUND', '职位不存在。');
  const patch = [];
  const values = [];
  if (input.status !== undefined) {
    if (!Object.hasOwn(JOB_STATUSES, input.status)) throw new HttpError(400, 'VALIDATION', '职位状态不合法。');
    patch.push('status = ?');
    values.push(input.status);
    if (input.status === 'draft') {
      patch.push("approval_status = 'pending_approval'");
    }
  }
  if (input.approval_status !== undefined) {
    if (!['pending_approval', 'approved', 'rejected'].includes(input.approval_status)) {
      throw new HttpError(400, 'VALIDATION', '审批状态不合法。');
    }
    patch.push('approval_status = ?');
    values.push(input.approval_status);
  }
  if (input.jd !== undefined) {
    patch.push('jd = ?');
    values.push(String(input.jd).slice(0, 5000));
  }
  if (input.rubric_id !== undefined) {
    if (input.rubric_id) {
      const rubric = db.prepare('SELECT id FROM rubrics WHERE id = ? AND tenant_id = ?').get(input.rubric_id, user.tenant_id);
      if (!rubric) throw new HttpError(400, 'VALIDATION', '评分标准不存在。');
    }
    patch.push('rubric_id = ?');
    values.push(input.rubric_id || null);
  }
  if (!patch.length) throw new HttpError(400, 'VALIDATION', '没有可更新的字段。');
  db.prepare(`UPDATE jobs SET ${patch.join(', ')}, updated_at = ? WHERE id = ? AND tenant_id = ?`).run(
    ...values,
    nowIsoString(),
    jobId,
    user.tenant_id,
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'job.updated',
    entityType: 'job',
    entityId: jobId,
    metadata: { fields: Object.keys(input) },
  });
  return getJob(db, user, jobId);
}

export function publishJob(db, user, jobId, channelId) {
  requireCanManage(user);
  const job = db.prepare('SELECT * FROM jobs WHERE id = ? AND tenant_id = ?').get(jobId, user.tenant_id);
  if (!job) throw new HttpError(404, 'JOB_NOT_FOUND', '职位不存在。');
  if (job.approval_status !== 'approved') {
    throw new HttpError(409, 'APPROVAL_REQUIRED', '职位尚未审批通过，不能发布。');
  }
  const channel = db.prepare('SELECT * FROM channels WHERE id = ? AND tenant_id = ?').get(channelId, user.tenant_id);
  if (!channel) throw new HttpError(404, 'CHANNEL_NOT_FOUND', '渠道不存在。');
  if (channel.provider !== 'career_site' && channel.provider !== 'wechat' && channel.status !== 'connected') {
    throw new HttpError(
      400,
      'CHANNEL_NOT_CONNECTED',
      '该渠道尚未连接。请先配置客户企业账号与官方 API/合作；InterviewOS 不伪造发布结果。',
    );
  }
  const existing = db
    .prepare('SELECT * FROM job_postings WHERE job_id = ? AND channel_id = ?')
    .get(jobId, channelId);
  if (existing) {
    db.prepare("UPDATE job_postings SET status = 'published', published_at = ?, last_sync_at = ? WHERE id = ?").run(
      nowIsoString(),
      nowIsoString(),
      existing.id,
    );
    return { posting: db.prepare('SELECT * FROM job_postings WHERE id = ?').get(existing.id) };
  }
  const id = newId('post');
  db.prepare(
    'INSERT INTO job_postings (id, tenant_id, job_id, channel_id, status, url, note, published_at, last_sync_at, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)',
  ).run(id, user.tenant_id, jobId, channelId, 'published', null, '发布到自有渠道', nowIsoString(), nowIsoString(), nowIsoString());
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'job.published',
    entityType: 'job',
    entityId: jobId,
    metadata: { channel_id: channelId, provider: channel.provider },
  });
  return { posting: db.prepare('SELECT * FROM job_postings WHERE id = ?').get(id) };
}

export function listApplications(db, user, { jobId } = {}) {
  if (!['admin', 'recruiter', 'interviewer', 'observer', 'auditor'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能查看候选人流程。');
  }
  const filters = ['ap.tenant_id = ?'];
  const params = [user.tenant_id];
  if (jobId) {
    filters.push('ap.job_id = ?');
    params.push(jobId);
  }
  return db
    .prepare(
      `SELECT ap.*, c.name AS candidate_name, c.email AS candidate_email, j.title AS job_title
       FROM applications ap
       JOIN candidates c ON c.id = ap.candidate_id
       JOIN jobs j ON j.id = ap.job_id
       WHERE ${filters.join(' AND ')}
       ORDER BY ap.updated_at DESC, ap.created_at DESC`,
    )
    .all(...params)
    .map((application) => ({
      id: application.id,
      job_id: application.job_id,
      candidate_id: application.candidate_id,
      candidate_name: application.candidate_name,
      candidate_email: application.candidate_email,
      job_title: application.job_title,
      stage: application.stage,
      stage_label: APPLICATION_STAGES[application.stage] || application.stage,
      source: application.source,
      notes: application.notes,
      created_at: application.created_at,
      updated_at: application.updated_at,
    }));
}

export function createApplication(db, user, input) {
  requireCanManage(user);
  const job = db.prepare('SELECT * FROM jobs WHERE id = ? AND tenant_id = ?').get(String(input.job_id || ''), user.tenant_id);
  if (!job) throw new HttpError(400, 'VALIDATION', '职位不存在。');
  let candidate = db
    .prepare('SELECT * FROM candidates WHERE tenant_id = ? AND lower(email) = lower(?)')
    .get(user.tenant_id, String(input.email || '').trim());
  const name = String(input.name || '').trim().slice(0, 120);
  if (!name) throw new HttpError(400, 'VALIDATION', '候选人姓名必填。');
  const timestamp = nowIsoString();
  if (!candidate) {
    const candidateId = newId('cand');
    db.prepare(
      'INSERT INTO candidates (id, tenant_id, name, email, phone, source, resume_text, tags_json, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)',
    ).run(
      candidateId,
      user.tenant_id,
      name,
      input.email ? String(input.email).trim() : null,
      input.phone ? String(input.phone).trim() : null,
      input.source ? String(input.source).slice(0, 80) : 'manual',
      input.resume_text ? String(input.resume_text).slice(0, 20000) : null,
      '[]',
      user.id,
      timestamp,
      timestamp,
    );
    candidate = db.prepare('SELECT * FROM candidates WHERE id = ?').get(candidateId);
  }
  const duplicate = db
    .prepare('SELECT id FROM applications WHERE tenant_id = ? AND job_id = ? AND candidate_id = ?')
    .get(user.tenant_id, job.id, candidate.id);
  if (duplicate) throw new HttpError(409, 'APPLICATION_EXISTS', '该候选人已申请这个职位。');
  const id = newId('app');
  db.prepare(
    'INSERT INTO applications (id, tenant_id, job_id, candidate_id, stage, source, notes, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)',
  ).run(id, user.tenant_id, job.id, candidate.id, 'new', input.source || 'manual', input.notes || null, user.id, timestamp, timestamp);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'application.created',
    entityType: 'job',
    entityId: job.id,
    metadata: { application_id: id, candidate_id: candidate.id },
  });
  return { id, job_id: job.id, candidate_id: candidate.id, candidate_name: candidate.name, stage: 'new' };
}

export function updateApplication(db, user, applicationId, input) {
  requireCanManage(user);
  const application = db
    .prepare('SELECT * FROM applications WHERE id = ? AND tenant_id = ?')
    .get(applicationId, user.tenant_id);
  if (!application) throw new HttpError(404, 'APPLICATION_NOT_FOUND', '申请不存在。');
  if (input.stage !== undefined && !Object.hasOwn(APPLICATION_STAGES, input.stage)) {
    throw new HttpError(400, 'VALIDATION', '申请阶段不合法。');
  }
  const timestamp = nowIsoString();
  db.prepare(
    `UPDATE applications SET stage = COALESCE(?, stage), notes = COALESCE(?, notes), updated_at = ? WHERE id = ?`,
  ).run(input.stage || null, input.notes === undefined ? null : String(input.notes).slice(0, 2000), timestamp, applicationId);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'application.updated',
    entityType: 'application',
    entityId: applicationId,
    metadata: { stage: input.stage || application.stage },
  });
  return listApplications(db, user, { jobId: application.job_id }).find((row) => row.id === applicationId);
}

export function recruitingOverview(db, user) {
  const jobs = listJobs(db, user);
  const applications = listApplications(db, user);
  return {
    jobs: jobs.length,
    active_jobs: jobs.filter((job) => job.status === 'recruiting').length,
    applications: applications.length,
    pipeline: Object.entries(APPLICATION_STAGES).map(([stage, label]) => ({
      stage,
      label,
      count: applications.filter((application) => application.stage === stage).length,
    })),
    recent_jobs: jobs.slice(0, 5),
    recent_applications: applications.slice(0, 8),
    channels: listChannels(db, user),
  };
}

export { recordUsage };
