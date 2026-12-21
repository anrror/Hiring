import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import {
  demoTranscript,
  evaluateTranscript,
  transcribeAudio,
} from './providers.js';
import { describeExternalConfig } from './config.js';
import { newId } from './db.js';
import { recordAiHours, recordUsage } from './usage.js';
import { assertAiQuota } from './quota.js';
import { randomToken, sha256Hex, verifyPassword } from './security.js';
import { verifyTotp } from './totp.js';

export class HttpError extends Error {
  constructor(status, code, message) {
    super(message);
    this.name = 'HttpError';
    this.status = status;
    this.code = code;
  }
}

export const SCOPES = ['record', 'transcribe', 'ai_evaluate'];
export const SCOPE_LABELS = {
  record: '录制/上传面试音频',
  transcribe: '将音频转写为文字',
  ai_evaluate: '使用 AI 生成证据化评分草稿',
};
export const SESSION_STATUSES = {
  awaiting_consent: '待候选人同意',
  ready: '可采集',
  processing: '处理中',
  transcript_ready: '待 AI 评估',
  review: '待人工复核',
  completed: '已完成',
  manual: '手动模式',
  consent_revoked: '已撤回同意',
  failed: '处理失败',
  cancelled: '已取消',
};

const nowIso = () => new Date().toISOString();
const json = (value) => JSON.stringify(value ?? null);
const parseJson = (value, fallback) => {
  try {
    return value ? JSON.parse(value) : fallback;
  } catch {
    return fallback;
  }
};
const asDate = (iso) => new Date(iso);
const isoPlus = (date, { hours = 0, days = 0 }) =>
  new Date(date.getTime() + hours * 3600_000 + days * 86_400_000).toISOString();

function transaction(db, fn) {
  db.exec('BEGIN');
  try {
    const result = fn();
    db.exec('COMMIT');
    return result;
  } catch (error) {
    db.exec('ROLLBACK');
    throw error;
  }
}

function audit(db, { tenantId, actorType, actorId, action, entityType, entityId, metadata }) {
  db.prepare(
    `INSERT INTO audit_logs (id, tenant_id, actor_type, actor_id, action, entity_type, entity_id, metadata_json, created_at)
     VALUES (?,?,?,?,?,?,?,?,?)`,
  ).run(
    newId('audit'),
    tenantId,
    actorType,
    actorId || null,
    action,
    entityType,
    entityId || null,
    json(metadata || {}),
    nowIso(),
  );
}

export const auditLog = audit;
export const nowIsoString = nowIso;
export function parseJsonValue(value, fallback) {
  return parseJson(value, fallback);
}

export function publicUser(user) {
  return {
    id: user.id,
    name: user.name,
    email: user.email,
    role: user.role,
    tenantId: user.tenant_id,
    tenantName: user.tenant_name,
    isPlatformAdmin: Boolean(user.is_platform_admin),
  };
}

function userRow(db, id) {
  return db
    .prepare(
      `SELECT u.*, t.name AS tenant_name
       FROM users u JOIN tenants t ON t.id = u.tenant_id
       WHERE u.id = ? AND u.active = 1`,
    )
    .get(id);
}

export function login(db, config, { email, password, mfa_code, mfaCode }) {
  const normalized = String(email || '').trim().toLowerCase();
  const row = db
    .prepare(
      `SELECT u.*, t.name AS tenant_name
       FROM users u JOIN tenants t ON t.id = u.tenant_id
       WHERE lower(u.email) = ? AND u.active = 1`,
    )
    .get(normalized);
  if (!row || !verifyPassword(password, row.password_hash)) {
    throw new HttpError(401, 'INVALID_CREDENTIALS', '邮箱或密码不正确。');
  }
  if (row.mfa_enabled) {
    const supplied = String(mfa_code ?? mfaCode ?? '').trim();
    if (!supplied) {
      throw new HttpError(401, 'MFA_REQUIRED', '该账号已启用两步验证，请输入验证码。');
    }
    if (!verifyTotp(row.mfa_secret, supplied)) {
      throw new HttpError(401, 'MFA_INVALID', '两步验证码不正确。');
    }
  }
  const token = randomToken(32);
  const expiresAt = isoPlus(new Date(), { hours: config.sessionTtlHours });
  db.prepare(
    'INSERT INTO auth_sessions (token_hash, user_id, expires_at, created_at) VALUES (?,?,?,?)',
  ).run(sha256Hex(token), row.id, expiresAt, nowIso());
  audit(db, {
    tenantId: row.tenant_id,
    actorType: 'user',
    actorId: row.id,
    action: 'auth.login',
    entityType: 'user',
    entityId: row.id,
  });
  return { token, user: publicUser(row), expiresAt };
}

export function logout(db, token) {
  if (token) db.prepare('DELETE FROM auth_sessions WHERE token_hash = ?').run(sha256Hex(token));
}

export function getUserByToken(db, token) {
  if (!token) return null;
  const row = db
    .prepare(
      `SELECT u.*, t.name AS tenant_name, a.expires_at
       FROM auth_sessions a
       JOIN users u ON u.id = a.user_id
       JOIN tenants t ON t.id = u.tenant_id
       WHERE a.token_hash = ? AND u.active = 1`,
    )
    .get(sha256Hex(token));
  if (!row) return null;
  if (asDate(row.expires_at).getTime() <= Date.now()) {
    db.prepare('DELETE FROM auth_sessions WHERE token_hash = ?').run(sha256Hex(token));
    return null;
  }
  return row;
}

function sessionRow(db, tenantId, id) {
  return db
    .prepare(
      `SELECT s.*, u.name AS interviewer_name, c.name AS created_by_name,
              r.name AS rubric_name, r.version AS rubric_version
       FROM sessions s
       JOIN users u ON u.id = s.interviewer_id
       JOIN users c ON c.id = s.created_by
       JOIN rubrics r ON r.id = s.rubric_id
       WHERE s.id = ? AND s.tenant_id = ?`,
    )
    .get(id, tenantId);
}

function assertSessionAccess(user, session, { write = false, db = null } = {}) {
  if (!session) throw new HttpError(404, 'SESSION_NOT_FOUND', '面试会话不存在。');
  if (user.role === 'auditor') {
    throw new HttpError(403, 'AUDITOR_NO_CONTENT', '审计角色只能查看审计日志，不能查看面试内容。');
  }
  let visible;
  if (user.role === 'interviewer') {
    visible = session.interviewer_id === user.id || session.created_by === user.id;
  } else if (user.role === 'observer') {
    // Observers only see sessions they are explicitly invited to.
    const granted = db
      ? db
          .prepare('SELECT 1 AS ok FROM session_observers WHERE session_id = ? AND user_id = ? AND tenant_id = ?')
          .get(session.id, user.id, user.tenant_id)
      : null;
    visible = Boolean(granted);
  } else {
    visible = ['admin', 'recruiter'].includes(user.role);
  }
  if (!visible) throw new HttpError(403, 'FORBIDDEN', '你没有权限查看这场面试。');
  if (write && !['admin', 'recruiter', 'interviewer'].includes(user.role)) {
    throw new HttpError(403, 'READ_ONLY', '当前角色只能查看，不能修改。');
  }
}

export function listObservers(db, user, sessionId) {
  const session = sessionRow(db, user.tenant_id, sessionId);
  if (!session) throw new HttpError(404, 'SESSION_NOT_FOUND', '面试会话不存在。');
  if (!['admin', 'recruiter', 'interviewer'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能查看观察员。');
  }
  return db
    .prepare(
      `SELECT so.user_id, so.created_at, u.name, u.email, u.role
       FROM session_observers so JOIN users u ON u.id = so.user_id
       WHERE so.session_id = ? AND so.tenant_id = ? ORDER BY so.created_at ASC`,
    )
    .all(sessionId, user.tenant_id);
}

export function addObserver(db, user, sessionId, observerId) {
  const session = sessionRow(db, user.tenant_id, sessionId);
  assertSessionAccess(user, session, { write: true, db });
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以邀请观察员。');
  }
  const observer = db
    .prepare("SELECT id, name, email, role FROM users WHERE id = ? AND tenant_id = ? AND active = 1 AND role = 'observer'")
    .get(observerId, user.tenant_id);
  if (!observer) throw new HttpError(400, 'VALIDATION', '观察员必须是当前租户的有效观察员账号。');
  const exists = db
    .prepare('SELECT 1 AS ok FROM session_observers WHERE session_id = ? AND user_id = ?')
    .get(sessionId, observerId);
  if (exists) throw new HttpError(409, 'OBSERVER_EXISTS', '该观察员已获授权。');
  db.prepare(
    'INSERT INTO session_observers (session_id, user_id, tenant_id, created_by, created_at) VALUES (?,?,?,?,?)',
  ).run(sessionId, observerId, user.tenant_id, user.id, nowIso());
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'observer.granted',
    entityType: 'session',
    entityId: sessionId,
    metadata: { observer_id: observerId },
  });
  return { ok: true };
}

export function removeObserver(db, user, sessionId, observerId) {
  const session = sessionRow(db, user.tenant_id, sessionId);
  assertSessionAccess(user, session, { write: true, db });
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以撤销观察员。');
  }
  const result = db
    .prepare('DELETE FROM session_observers WHERE session_id = ? AND user_id = ? AND tenant_id = ?')
    .run(sessionId, observerId, user.tenant_id);
  if (!result.changes) throw new HttpError(404, 'OBSERVER_NOT_FOUND', '未找到该观察员授权。');
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'observer.removed',
    entityType: 'session',
    entityId: sessionId,
    metadata: { observer_id: observerId },
  });
  return { ok: true };
}

function consentRows(db, sessionId) {
  return db
    .prepare(
      `SELECT * FROM consents WHERE session_id = ?
       ORDER BY created_at ASC, rowid ASC`,
    )
    .all(sessionId);
}

export function consentSummary(db, sessionId) {
  const summary = {};
  for (const scope of SCOPES) {
    const row = db
      .prepare(
        `SELECT * FROM consents WHERE session_id = ? AND scope = ?
         ORDER BY created_at DESC, rowid DESC LIMIT 1`,
      )
      .get(sessionId, scope);
    summary[scope] = row
      ? {
          status: row.status,
          method: row.method,
          text_version: row.text_version,
          participant_type: row.participant_type,
          participant_name: row.participant_name,
          created_at: row.created_at,
          revoked_at: row.revoked_at,
          note: row.note,
        }
      : { status: 'not_requested' };
    summary[scope].label = SCOPE_LABELS[scope];
  }
  return summary;
}

function latestTranscript(db, sessionId) {
  const transcript = db
    .prepare(
      `SELECT * FROM transcripts WHERE session_id = ? ORDER BY version DESC LIMIT 1`,
    )
    .get(sessionId);
  if (!transcript) return null;
  const segments = db
    .prepare('SELECT * FROM segments WHERE transcript_id = ? ORDER BY seq ASC')
    .all(transcript.id);
  return { ...transcript, segments };
}

function evaluationWithItems(db, evaluationId) {
  const evaluation = db.prepare('SELECT * FROM evaluations WHERE id = ?').get(evaluationId);
  if (!evaluation) return null;
  const items = db
    .prepare('SELECT * FROM evaluation_items WHERE evaluation_id = ? ORDER BY rowid ASC')
    .all(evaluation.id)
    .map((item) => ({
      ...item,
      evidence: parseJson(item.evidence_json, []),
      missing: parseJson(item.missing_json, []),
      reviewed: Boolean(item.reviewed),
      human_review_required: Boolean(item.human_review_required),
    }));
  return {
    ...evaluation,
    human_final: Boolean(evaluation.human_final),
    items,
    revisions: db
      .prepare('SELECT COUNT(*) AS n FROM evaluation_revisions WHERE evaluation_id = ?')
      .get(evaluation.id).n,
  };
}

function latestEvaluation(db, sessionId) {
  const row = db
    .prepare('SELECT id FROM evaluations WHERE session_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 1')
    .get(sessionId);
  return row ? evaluationWithItems(db, row.id) : null;
}

function audioAsset(db, sessionId) {
  return (
    db
      .prepare(
        `SELECT * FROM audio_assets WHERE session_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 1`,
      )
      .get(sessionId) || null
  );
}

function serializeConsent(summary) {
  return SCOPES.map((scope) => ({
    scope,
    label: SCOPE_LABELS[scope],
    status: summary[scope].status,
    method: summary[scope].method || null,
    text_version: summary[scope].text_version || null,
    created_at: summary[scope].created_at || null,
    revoked_at: summary[scope].revoked_at || null,
  }));
}

function sessionSummary(db, session) {
  const consent = consentSummary(db, session.id);
  const evaluation = latestEvaluation(db, session.id);
  return {
    id: session.id,
    title: session.title,
    candidate_name: session.candidate_name,
    candidate_email: session.candidate_email,
    job_title: session.job_title,
    mode: session.mode,
    status: session.status,
    status_label: SESSION_STATUSES[session.status] || session.status,
    interviewer_id: session.interviewer_id,
    interviewer_name: session.interviewer_name,
    created_by: session.created_by,
    rubric_id: session.rubric_id,
    rubric_name: session.rubric_name,
    rubric_version: session.rubric_version,
    scheduled_at: session.scheduled_at,
    last_error: session.last_error || null,
    last_error_stage: session.last_error_stage || null,
    created_at: session.created_at,
    updated_at: session.updated_at,
    consent,
    consent_complete: ['ready', 'processing', 'transcript_ready', 'review', 'completed'].includes(
      session.status,
    ),
    has_evaluation: Boolean(evaluation),
    evaluation_status: evaluation?.status || null,
  };
}

export function getSessionDetail(db, config, user, sessionId, { includeAudit = true } = {}) {
  const session = sessionRow(db, user.tenant_id, sessionId);
  assertSessionAccess(user, session, { db });
  const consent = consentSummary(db, session.id);
  const audio = audioAsset(db, session.id);
  const transcript = latestTranscript(db, session.id);
  const evaluation = latestEvaluation(db, session.id);
  const canEdit = ['admin', 'recruiter', 'interviewer'].includes(user.role);
  const candidateLink = canEdit
    ? `${config.publicBaseUrl}/consent/${session.consent_token}`
    : null;
  const audits =
    includeAudit && ['admin', 'recruiter'].includes(user.role)
      ? db
          .prepare(
            `SELECT * FROM audit_logs WHERE tenant_id = ? AND entity_id = ?
             ORDER BY created_at DESC, rowid DESC LIMIT 30`,
          )
          .all(user.tenant_id, session.id)
          .map((a) => ({ ...a, metadata: parseJson(a.metadata_json, {}) }))
      : [];
  return {
    ...sessionSummary(db, session),
    consent_token_expires_at: session.consent_token_expires_at,
    candidate_link: candidateLink,
    manual_notes: session.manual_notes,
    consent_detail: serializeConsent(consent),
    audio: audio
      ? {
          id: audio.id,
          filename: audio.filename,
          mime: audio.mime,
          size: audio.size,
          created_at: audio.created_at,
        }
      : null,
    transcript: transcript
      ? {
          id: transcript.id,
          version: transcript.version,
          provider: transcript.provider,
          status: transcript.status,
          created_at: transcript.created_at,
          segments: transcript.segments,
        }
      : null,
    evaluation,
    rubric: (() => {
      const row = db.prepare('SELECT * FROM rubrics WHERE id = ?').get(session.rubric_id);
      return row
        ? {
            id: row.id,
            name: row.name,
            job_family: row.job_family,
            version: row.version,
            competencies: parseJson(row.competencies_json, []),
          }
        : null;
    })(),
    can_edit: canEdit,
    audit: audits,
  };
}

export function listSessions(db, user, { status, q } = {}) {
  if (user.role === 'auditor') return [];
  let rows;
  if (user.role === 'interviewer') {
    rows = db
      .prepare(
        `SELECT s.*, u.name AS interviewer_name, c.name AS created_by_name,
                r.name AS rubric_name, r.version AS rubric_version
         FROM sessions s
         JOIN users u ON u.id = s.interviewer_id
         JOIN users c ON c.id = s.created_by
         JOIN rubrics r ON r.id = s.rubric_id
         WHERE s.tenant_id = ? AND (s.interviewer_id = ? OR s.created_by = ?)
         ORDER BY s.created_at DESC`,
      )
      .all(user.tenant_id, user.id, user.id);
  } else if (user.role === 'observer') {
    rows = db
      .prepare(
        `SELECT s.*, u.name AS interviewer_name, c.name AS created_by_name,
                r.name AS rubric_name, r.version AS rubric_version
         FROM sessions s
         JOIN users u ON u.id = s.interviewer_id
         JOIN users c ON c.id = s.created_by
         JOIN rubrics r ON r.id = s.rubric_id
         JOIN session_observers so ON so.session_id = s.id
         WHERE s.tenant_id = ? AND so.user_id = ?
         ORDER BY s.created_at DESC`,
      )
      .all(user.tenant_id, user.id);
  } else {
    rows = db
      .prepare(
        `SELECT s.*, u.name AS interviewer_name, c.name AS created_by_name,
                r.name AS rubric_name, r.version AS rubric_version
         FROM sessions s
         JOIN users u ON u.id = s.interviewer_id
         JOIN users c ON c.id = s.created_by
         JOIN rubrics r ON r.id = s.rubric_id
         WHERE s.tenant_id = ?
         ORDER BY s.created_at DESC`,
      )
      .all(user.tenant_id);
  }
  let out = rows.map((s) => sessionSummary(db, s));
  if (status) out = out.filter((s) => s.status === status);
  if (q) {
    const needle = String(q).toLowerCase();
    out = out.filter((s) =>
      [s.title, s.candidate_name, s.job_title, s.interviewer_name]
        .join(' ')
        .toLowerCase()
        .includes(needle),
    );
  }
  return out;
}

export function getDashboard(db, user) {
  if (user.role === 'auditor') {
    return {
      counts: { total: 0, awaiting_consent: 0, review: 0, completed: 0 },
      recent: [],
      audit_count: db
        .prepare('SELECT COUNT(*) AS n FROM audit_logs WHERE tenant_id = ?')
        .get(user.tenant_id).n,
    };
  }
  const sessions = listSessions(db, user);
  return {
    counts: {
      total: sessions.length,
      awaiting_consent: sessions.filter((s) => s.status === 'awaiting_consent').length,
      review: sessions.filter((s) => s.status === 'review').length,
      completed: sessions.filter((s) => s.status === 'completed').length,
    },
    recent: sessions.slice(0, 6),
  };
}

function rubricRow(db, user, rubricId) {
  const row = db
    .prepare('SELECT * FROM rubrics WHERE id = ? AND tenant_id = ?')
    .get(rubricId, user.tenant_id);
  if (!row) throw new HttpError(404, 'RUBRIC_NOT_FOUND', '评分标准不存在。');
  return row;
}

function rubricPublic(row) {
  return {
    id: row.id,
    name: row.name,
    job_family: row.job_family,
    version: row.version,
    created_by: row.created_by,
    created_at: row.created_at,
    competency_count: parseJson(row.competencies_json, []).length,
  };
}

export function listRubrics(db, user) {
  return db
    .prepare(
      'SELECT * FROM rubrics WHERE tenant_id = ? ORDER BY created_at ASC',
    )
    .all(user.tenant_id)
    .map(rubricPublic);
}

export function getRubric(db, user, rubricId) {
  const row = rubricRow(db, user, rubricId);
  return {
    ...rubricPublic(row),
    competencies: parseJson(row.competencies_json, []),
  };
}

function validateRubricInput(input, current = {}) {
  const name = String(input.name ?? current.name ?? '').trim().slice(0, 100);
  const jobFamily = String(input.job_family ?? current.job_family ?? '').trim().slice(0, 80);
  if (!name) throw new HttpError(400, 'VALIDATION', '评分标准名称必填。');
  if (!jobFamily) throw new HttpError(400, 'VALIDATION', '岗位族必填。');
  const rawCompetencies = input.competencies ?? current.competencies;
  if (!Array.isArray(rawCompetencies) || rawCompetencies.length < 1 || rawCompetencies.length > 8) {
    throw new HttpError(400, 'VALIDATION', '能力项数量需在 1–8 个之间。');
  }
  const seen = new Set();
  const competencies = rawCompetencies.map((raw, index) => {
    const key = String(raw.key || '').trim().toLowerCase();
    if (!/^[a-z][a-z0-9_]{1,40}$/.test(key)) {
      throw new HttpError(400, 'VALIDATION', `第 ${index + 1} 个能力项的 key 需为小写字母/数字/下划线，且以字母开头。`);
    }
    if (seen.has(key)) throw new HttpError(400, 'VALIDATION', `能力项 key 重复：${key}`);
    seen.add(key);
    const title = String(raw.title || '').trim().slice(0, 80);
    if (!title) throw new HttpError(400, 'VALIDATION', `第 ${index + 1} 个能力项缺少标题。`);
    const description = String(raw.description || '').trim().slice(0, 1000);
    const keywords = (Array.isArray(raw.keywords) ? raw.keywords : String(raw.keywords || '').split(/[,，]/))
      .map((keyword) => String(keyword).trim())
      .filter(Boolean)
      .slice(0, 20);
    if (!keywords.length) throw new HttpError(400, 'VALIDATION', `“${title}”至少需要一个关键词。`);
    const anchors = {};
    for (const score of [1, 2, 3, 4, 5]) {
      const anchor = String(raw.anchors?.[score] ?? raw.anchors?.[String(score)] ?? '').trim().slice(0, 500);
      if (!anchor) throw new HttpError(400, 'VALIDATION', `“${title}”缺少 ${score} 分行为锚点。`);
      anchors[score] = anchor;
    }
    return { key, title, description, keywords, anchors };
  });
  return { name, jobFamily, competencies };
}

export function createRubric(db, user, input) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以创建评分标准。');
  }
  const { name, jobFamily, competencies } = validateRubricInput(input);
  const duplicate = db
    .prepare('SELECT id FROM rubrics WHERE tenant_id = ? AND name = ? AND job_family = ?')
    .get(user.tenant_id, name, jobFamily);
  if (duplicate) {
    throw new HttpError(
      409,
      'RUBRIC_EXISTS',
      '同名岗位族的评分标准已存在；请打开原评分标准，使用“复制为新版本”。',
    );
  }
  const id = newId('rubric');
  db.prepare(
    `INSERT INTO rubrics (id, tenant_id, name, job_family, version, competencies_json, created_by, created_at)
     VALUES (?,?,?,?,?,?,?,?)`,
  ).run(id, user.tenant_id, name, jobFamily, 'v1', json(competencies), user.id, nowIso());
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'rubric.created',
    entityType: 'rubric',
    entityId: id,
    metadata: { name, job_family: jobFamily, competencies: competencies.length },
  });
  return getRubric(db, user, id);
}

function nextVersion(db, user, source) {
  const versions = db
    .prepare(
      'SELECT version FROM rubrics WHERE tenant_id = ? AND name = ? AND job_family = ?',
    )
    .all(user.tenant_id, source.name, source.job_family)
    .map((row) => /^v(\d+)$/i.exec(String(row.version || '')))
    .filter(Boolean)
    .map((match) => Number(match[1]));
  if (!versions.length) return 'v1';
  return `v${Math.max(...versions) + 1}`;
}

export function createRubricVersion(db, user, rubricId, input = {}) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以创建评分标准新版本。');
  }
  const source = rubricRow(db, user, rubricId);
  const current = {
    name: source.name,
    job_family: source.job_family,
    competencies: parseJson(source.competencies_json, []),
  };
  const { name, jobFamily, competencies } = validateRubricInput(input, current);
  const id = newId('rubric');
  const version = nextVersion(db, user, source);
  db.prepare(
    `INSERT INTO rubrics (id, tenant_id, name, job_family, version, competencies_json, created_by, created_at)
     VALUES (?,?,?,?,?,?,?,?)`,
  ).run(id, user.tenant_id, name, jobFamily, version, json(competencies), user.id, nowIso());
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'rubric.versioned',
    entityType: 'rubric',
    entityId: id,
    metadata: { source_rubric_id: source.id, from_version: source.version, to_version: version, competencies: competencies.length },
  });
  return getRubric(db, user, id);
}

export function listUsers(db, user) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    return [
      {
        id: user.id,
        name: user.name,
        email: user.email,
        role: user.role,
      },
    ];
  }
  return db
    .prepare(
      'SELECT id, name, email, role FROM users WHERE tenant_id = ? AND active = 1 ORDER BY role, name',
    )
    .all(user.tenant_id);
}

export function createSession(db, config, user, input) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能创建面试。');
  }
  const title = String(input.title || '').trim();
  const candidateName = String(input.candidate_name || '').trim();
  const candidateEmail = String(input.candidate_email || '').trim().toLowerCase();
  const jobTitle = String(input.job_title || '').trim();
  const mode = String(input.mode || '').trim();
  const rubricId = String(input.rubric_id || '').trim();
  if (!candidateName) throw new HttpError(400, 'VALIDATION', '候选人姓名必填。');
  if (!jobTitle) throw new HttpError(400, 'VALIDATION', '岗位必填。');
  if (!['onsite', 'video'].includes(mode)) {
    throw new HttpError(400, 'VALIDATION', 'V1.0 Evidence Core 只支持“现场/视频”；电话桥在 V1.1。');
  }
  if (candidateEmail && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(candidateEmail)) {
    throw new HttpError(400, 'VALIDATION', '候选人邮箱格式不正确。');
  }
  const rubric = db
    .prepare('SELECT * FROM rubrics WHERE id = ? AND tenant_id = ?')
    .get(rubricId, user.tenant_id);
  if (!rubric) throw new HttpError(400, 'VALIDATION', '请选择当前租户的评分标准。');
  let interviewerId = String(input.interviewer_id || user.id).trim();
  if (user.role === 'interviewer') interviewerId = user.id;
  const interviewer = db
    .prepare(
      `SELECT id, role FROM users WHERE id = ? AND tenant_id = ? AND active = 1`,
    )
    .get(interviewerId, user.tenant_id);
  if (!interviewer || !['admin', 'recruiter', 'interviewer'].includes(interviewer.role)) {
    throw new HttpError(400, 'VALIDATION', '面试官必须是当前租户的有效用户。');
  }
  const id = newId('ses');
  const token = randomToken(24);
  const now = nowIso();
  const expires = isoPlus(new Date(), { days: config.consentTtlDays });
  const sessionTitle = title || `${candidateName} · ${jobTitle}`;
  db.prepare(
    `INSERT INTO sessions
      (id, tenant_id, title, candidate_name, candidate_email, job_title, mode, status,
       consent_token, consent_token_expires_at, interviewer_id, created_by, rubric_id,
       scheduled_at, manual_notes, created_at, updated_at)
     VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
  ).run(
    id,
    user.tenant_id,
    sessionTitle,
    candidateName,
    candidateEmail || null,
    jobTitle,
    mode,
    'awaiting_consent',
    token,
    expires,
    interviewerId,
    user.id,
    rubric.id,
    input.scheduled_at || null,
    null,
    now,
    now,
  );
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'session.created',
    entityType: 'session',
    entityId: id,
    metadata: { mode, rubric_id: rubric.id },
  });
  return getSessionDetail(db, config, user, id);
}

export function rotateConsentLink(db, config, user, sessionId) {
  const session = sessionRow(db, user.tenant_id, sessionId);
  assertSessionAccess(user, session, { db });
  if (!['admin', 'recruiter', 'interviewer'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能更新同意链接。');
  }
  const token = randomToken(24);
  const expires = isoPlus(new Date(), { days: config.consentTtlDays });
  db.prepare(
    'UPDATE sessions SET consent_token = ?, consent_token_expires_at = ?, updated_at = ? WHERE id = ? AND tenant_id = ?',
  ).run(token, expires, nowIso(), sessionId, user.tenant_id);
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'consent.link_rotated',
    entityType: 'session',
    entityId: sessionId,
  });
  return { candidate_link: `${config.publicBaseUrl}/consent/${token}`, expires_at: expires };
}

function findSessionByToken(db, token) {
  return db
    .prepare(
      `SELECT s.*, u.name AS interviewer_name
       FROM sessions s JOIN users u ON u.id = s.interviewer_id
       WHERE s.consent_token = ?`,
    )
    .get(token);
}

function publicConsentView(db, config, session) {
  const summary = consentSummary(db, session.id);
  return {
    session: {
      id: session.id,
      title: session.title,
      candidate_name: session.candidate_name,
      job_title: session.job_title,
      mode: session.mode,
      status: session.status,
      status_label: SESSION_STATUSES[session.status] || session.status,
      interviewer_name: session.interviewer_name,
    },
    consent: serializeConsent(summary),
    text_version: config.consentTextVersion,
    expires_at: session.consent_token_expires_at,
    scopes: SCOPES.map((scope) => ({ key: scope, label: SCOPE_LABELS[scope] })),
  };
}

export function getPublicConsent(db, config, token) {
  const session = findSessionByToken(db, token);
  if (!session) throw new HttpError(404, 'CONSENT_NOT_FOUND', '同意链接不存在。');
  if (asDate(session.consent_token_expires_at).getTime() < Date.now()) {
    throw new HttpError(410, 'CONSENT_EXPIRED', '同意链接已过期，请联系面试官重新发送。');
  }
  return publicConsentView(db, config, session);
}

function purgeSessionContent(db, config, sessionId, actor) {
  const audio = db.prepare('SELECT * FROM audio_assets WHERE session_id = ?').all(sessionId);
  for (const asset of audio) safeUnlink(path.resolve(asset.path));
  db.prepare('DELETE FROM audio_assets WHERE session_id = ?').run(sessionId);
  db.prepare('DELETE FROM evaluations WHERE session_id = ?').run(sessionId);
  db.prepare('DELETE FROM transcripts WHERE session_id = ?').run(sessionId);
  const dir = path.join(config.uploadDir, sessionId);
  if (fs.existsSync(dir)) {
    try {
      fs.rmSync(dir, { recursive: true, force: true });
    } catch {
      // Best effort; the DB rows are already gone and the path is logged.
    }
  }
}

export function applyConsent(db, config, token, input) {
  const session = findSessionByToken(db, token);
  if (!session) throw new HttpError(404, 'CONSENT_NOT_FOUND', '同意链接不存在。');
  if (asDate(session.consent_token_expires_at).getTime() < Date.now()) {
    throw new HttpError(410, 'CONSENT_EXPIRED', '同意链接已过期，请联系面试官重新发送。');
  }
  const decision = String(input.decision || '').trim();
  const method = String(input.method || 'web_link').slice(0, 40);
  const note = input.note ? String(input.note).slice(0, 500) : null;
  const timestamp = nowIso();
  if (decision === 'withdraw') {
    return withdrawConsent(db, config, token, { method, note, ip: input.ip, userAgent: input.userAgent });
  }
  if (decision === 'refuse') {
    purgeSessionContent(db, config, session.id, { type: 'candidate' });
    for (const scope of SCOPES) {
      db.prepare(
        `INSERT INTO consents (id, session_id, scope, status, method, text_version, participant_type, participant_name, ip, user_agent, note, created_at, revoked_at)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,NULL)`,
      ).run(
        newId('consent'),
        session.id,
        scope,
        'refused',
        method,
        config.consentTextVersion,
        'candidate',
        session.candidate_name,
        input.ip || null,
        input.userAgent || null,
        note,
        timestamp,
      );
    }
    db.prepare(
      "UPDATE sessions SET status = 'manual', last_error = NULL, last_error_stage = NULL, updated_at = ? WHERE id = ?",
    ).run(timestamp, session.id);
    audit(db, {
      tenantId: session.tenant_id,
      actorType: 'candidate',
      actorId: null,
      action: 'consent.refused',
      entityType: 'session',
      entityId: session.id,
      metadata: { method, note },
    });
    return publicConsentView(db, config, sessionRow(db, session.tenant_id, session.id));
  }
  if (decision !== 'grant') {
    throw new HttpError(400, 'VALIDATION', 'decision 必须是 grant/refuse/withdraw。');
  }
  const requested = Array.isArray(input.scopes) ? input.scopes : [];
  const scopes = [...new Set(requested)].filter((scope) => SCOPES.includes(scope));
  if (!scopes.length) throw new HttpError(400, 'VALIDATION', '请至少选择一项同意范围。');
  if (!scopes.includes('record')) {
    throw new HttpError(400, 'VALIDATION', '录制/上传是转写与 AI 评估的前提。');
  }
  if ((scopes.includes('transcribe') || scopes.includes('ai_evaluate')) && !scopes.includes('record')) {
    throw new HttpError(400, 'VALIDATION', '转写与 AI 评估需要同时授权录制。');
  }
  const alreadyGranted = SCOPES.some((scope) => hasScope(db, session.id, scope));
  if (alreadyGranted) {
    throw new HttpError(
      409,
      'CONSENT_ALREADY_GRANTED',
      '已记录同意；如需变更授权范围，请先撤回全部同意，再重新选择。',
    );
  }
  for (const scope of scopes) {
    db.prepare(
      `INSERT INTO consents (id, session_id, scope, status, method, text_version, participant_type, participant_name, ip, user_agent, note, created_at, revoked_at)
       VALUES (?,?,?,?,?,?,?,?,?,?,?,?,NULL)`,
    ).run(
      newId('consent'),
      session.id,
      scope,
      'granted',
      method,
      config.consentTextVersion,
      'candidate',
      session.candidate_name,
      input.ip || null,
      input.userAgent || null,
      note,
      timestamp,
    );
  }
  const nextStatus = ['completed', 'review', 'transcript_ready', 'processing'].includes(session.status)
    ? session.status
    : 'ready';
  db.prepare(
    'UPDATE sessions SET status = ?, last_error = NULL, last_error_stage = NULL, updated_at = ? WHERE id = ?',
  ).run(nextStatus, timestamp, session.id);
  audit(db, {
    tenantId: session.tenant_id,
    actorType: 'candidate',
    actorId: null,
    action: 'consent.granted',
    entityType: 'session',
    entityId: session.id,
    metadata: { scopes, method, text_version: config.consentTextVersion },
  });
  return publicConsentView(db, config, sessionRow(db, session.tenant_id, session.id));
}

export function withdrawConsent(db, config, token, { method = 'web_link', note = null, ip, userAgent } = {}) {
  const session = findSessionByToken(db, token);
  if (!session) throw new HttpError(404, 'CONSENT_NOT_FOUND', '同意链接不存在。');
  const timestamp = nowIso();
  transaction(db, () => {
    for (const scope of SCOPES) {
      db.prepare(
        `INSERT INTO consents (id, session_id, scope, status, method, text_version, participant_type, participant_name, ip, user_agent, note, created_at, revoked_at)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
      ).run(
        newId('consent'),
        session.id,
        scope,
        'revoked',
        method,
        config.consentTextVersion,
        'candidate',
        session.candidate_name,
        ip || null,
        userAgent || null,
        note,
        timestamp,
        timestamp,
      );
    }
    purgeSessionContent(db, config, session.id, { type: 'candidate' });
    db.prepare(
      "UPDATE sessions SET status = 'consent_revoked', last_error = NULL, last_error_stage = NULL, updated_at = ? WHERE id = ?",
    ).run(timestamp, session.id);
    audit(db, {
      tenantId: session.tenant_id,
      actorType: 'candidate',
      actorId: null,
      action: 'consent.withdrawn',
      entityType: 'session',
      entityId: session.id,
      metadata: { method, note },
    });
  });
  return publicConsentView(db, config, sessionRow(db, session.tenant_id, session.id));
}

function hasScope(db, sessionId, scope) {
  const row = db
    .prepare(
      `SELECT status FROM consents WHERE session_id = ? AND scope = ?
       ORDER BY created_at DESC, rowid DESC LIMIT 1`,
    )
    .get(sessionId, scope);
  return row?.status === 'granted';
}

function restrictForConsent(db, session, scope) {
  if (!hasScope(db, session.id, scope)) {
    throw new HttpError(
      403,
      'CONSENT_REQUIRED',
      `候选人尚未同意：${SCOPE_LABELS[scope]}。请先取得同意，或改用无 AI 手动流程。`,
    );
  }
}

function setSessionFailure(db, user, sessionId, stage, error) {
  const message = String(error?.message || '外部服务调用失败').slice(0, 500);
  db.prepare(
    "UPDATE sessions SET status = 'failed', last_error = ?, last_error_stage = ?, updated_at = ? WHERE id = ?",
  ).run(message, stage, nowIso(), sessionId);
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: `${stage}.failed`,
    entityType: 'session',
    entityId: sessionId,
    metadata: { code: error?.code || 'PROVIDER_ERROR', message },
  });
}

function clearSessionFailure(db, sessionId) {
  db.prepare('UPDATE sessions SET last_error = NULL, last_error_stage = NULL WHERE id = ?').run(sessionId);
}

export function storeAudio(db, config, user, session, { tempPath, filename, mime, size, sha256 }) {
  assertSessionAccess(user, session, { write: true, db });
  restrictForConsent(db, session, 'record');
  const retryTranscribe = session.status === 'failed' && session.last_error_stage === 'transcribe';
  if (!['ready', 'processing', 'transcript_ready'].includes(session.status) && !retryTranscribe) {
    throw new HttpError(409, 'INVALID_STATE', '当前会话状态不允许上传音频。');
  }
  if (latestEvaluation(db, session.id)) {
    throw new HttpError(409, 'EVALUATION_EXISTS', '已生成评分卡，不能替换音频；请重新创建会话或先删除评估。');
  }
  const sessionDir = path.join(config.uploadDir, session.id);
  fs.mkdirSync(sessionDir, { recursive: true });
  const old = db.prepare('SELECT * FROM audio_assets WHERE session_id = ?').all(session.id);
  for (const oldAsset of old) safeUnlink(path.resolve(oldAsset.path));
  db.prepare('DELETE FROM audio_assets WHERE session_id = ?').run(session.id);
  const assetId = newId('audio');
  const ext = safeExtension(filename || 'audio.webm');
  const target = path.join(sessionDir, `${assetId}${ext}`);
  fs.copyFileSync(tempPath, target);
  safeUnlink(tempPath);
  const timestamp = nowIso();
  db.prepare(
    `INSERT INTO audio_assets (id, session_id, filename, mime, size, sha256, path, uploaded_by, created_at)
     VALUES (?,?,?,?,?,?,?,?,?)`,
  ).run(assetId, session.id, filename || path.basename(target), mime || null, size, sha256 || null, target, user.id, timestamp);
  db.prepare(
    "UPDATE sessions SET status = 'processing', last_error = NULL, last_error_stage = NULL, updated_at = ? WHERE id = ?",
  ).run(timestamp, session.id);
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'audio.uploaded',
    entityType: 'session',
    entityId: session.id,
    metadata: { filename, size, sha256 },
  });
  return { assetId, path: target };
}

function safeExtension(filename) {
  const ext = path.extname(String(filename || '')).toLowerCase();
  const allowed = ['.wav', '.mp3', '.m4a', '.webm', '.ogg', '.mp4', '.aac'];
  return allowed.includes(ext) ? ext : '.bin';
}

function safeUnlink(file) {
  try {
    if (file && fs.existsSync(file)) fs.unlinkSync(file);
  } catch {
    // Deletion is best effort; callers keep DB state and audit.
  }
}

function insertTranscript(db, session, { provider, segments }) {
  const version =
    db.prepare('SELECT COALESCE(MAX(version), 0) + 1 AS v FROM transcripts WHERE session_id = ?').get(session.id).v;
  const transcriptId = newId('tr');
  const timestamp = nowIso();
  db.prepare(
    'INSERT INTO transcripts (id, session_id, version, provider, status, created_at) VALUES (?,?,?,?,?,?)',
  ).run(transcriptId, session.id, version, provider, 'final', timestamp);
  const insert = db.prepare(
    `INSERT INTO segments (id, transcript_id, session_id, seq, speaker, channel, start_ms, end_ms, text, confidence, created_at)
     VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
  );
  for (let i = 0; i < segments.length; i += 1) {
    const s = segments[i];
    insert.run(
      newId('seg'),
      transcriptId,
      session.id,
      i,
      s.speaker || 'unknown',
      s.channel || 'unknown',
      s.start_ms ?? 0,
      s.end_ms ?? 0,
      s.text,
      s.confidence ?? null,
      timestamp,
    );
  }
  return transcriptId;
}

export async function transcribeSession(db, config, user, session) {
  assertSessionAccess(user, session, { write: true, db });
  restrictForConsent(db, session, 'transcribe');
  assertAiQuota(db, user.tenant_id);
  const asset = audioAsset(db, session.id);
  if (!asset) throw new HttpError(400, 'AUDIO_REQUIRED', '请先上传音频。');
  const retryTranscribe = session.status === 'failed' && session.last_error_stage === 'transcribe';
  if (!['processing', 'ready'].includes(session.status) && !retryTranscribe) {
    throw new HttpError(409, 'INVALID_STATE', '当前状态不允许转写。');
  }
  let result;
  try {
    result = await transcribeAudio({
      config,
      filePath: asset.path,
      filename: asset.filename,
    });
  } catch (error) {
    setSessionFailure(db, user, session.id, 'transcribe', error);
    throw error;
  }
  const transcriptId = transaction(db, () => {
    const id = insertTranscript(db, session, result);
    const audioMinutes = Math.max(0, Number(result.usage?.audio_minutes || 0));
    recordAiHours(db, {
      tenantId: user.tenant_id,
      sessionId: session.id,
      minutes: audioMinutes,
      transcriptId: id,
      provider: result.provider,
    });
    recordUsage(db, {
      tenantId: user.tenant_id,
      metric: 'asr_minutes',
      quantity: audioMinutes,
      unit: 'minute',
      source: 'transcription',
      refType: 'transcript',
      refId: id,
      idempotencyKey: 'asr_minutes:' + id,
      provider: result.provider,
      metadata: { session_id: session.id },
    });
    db.prepare(
      "UPDATE sessions SET status = 'transcript_ready', last_error = NULL, last_error_stage = NULL, updated_at = ? WHERE id = ?",
    ).run(nowIso(), session.id);
    audit(db, {
      tenantId: user.tenant_id,
      actorType: 'user',
      actorId: user.id,
      action: 'transcript.created',
      entityType: 'session',
      entityId: session.id,
      metadata: { provider: result.provider, segments: result.segments.length },
    });
    return id;
  });
  return transcriptId;
}

export async function demoTranscribeSession(db, config, user, session) {
  if (!config.enableDemoEndpoints) {
    throw new HttpError(404, 'DEMO_DISABLED', '演示端点已关闭。');
  }
  assertSessionAccess(user, session, { write: true, db });
  restrictForConsent(db, session, 'transcribe');
  assertAiQuota(db, user.tenant_id);
  const retryTranscribe = session.status === 'failed' && session.last_error_stage === 'transcribe';
  if (!['ready', 'processing'].includes(session.status) && !retryTranscribe) {
    throw new HttpError(409, 'INVALID_STATE', '当前状态不允许生成演示转录。');
  }
  const result = await demoTranscript();
  transaction(db, () => {
    const transcriptId = insertTranscript(db, session, result);
    const audioMinutes = Math.max(0, Number(result.usage?.audio_minutes || 0));
    recordAiHours(db, {
      tenantId: user.tenant_id,
      sessionId: session.id,
      minutes: audioMinutes,
      transcriptId,
      provider: result.provider,
    });
    recordUsage(db, {
      tenantId: user.tenant_id,
      metric: 'asr_minutes',
      quantity: audioMinutes,
      unit: 'minute',
      source: 'demo_transcription',
      refType: 'transcript',
      refId: transcriptId,
      idempotencyKey: `asr_minutes:${transcriptId}`,
      provider: result.provider,
      metadata: { session_id: session.id, demo: true },
    });
    db.prepare(
      "UPDATE sessions SET status = 'transcript_ready', last_error = NULL, last_error_stage = NULL, updated_at = ? WHERE id = ?",
    ).run(nowIso(), session.id);
    audit(db, {
      tenantId: user.tenant_id,
      actorType: 'user',
      actorId: user.id,
      action: 'transcript.demo_created',
      entityType: 'session',
      entityId: session.id,
      metadata: { provider: result.provider, segments: result.segments.length },
    });
  });
  return getSessionDetail(db, config, user, session.id);
}

export async function evaluateSession(db, config, user, session) {
  assertSessionAccess(user, session, { write: true, db });
  restrictForConsent(db, session, 'ai_evaluate');
  assertAiQuota(db, user.tenant_id);
  if (latestEvaluation(db, session.id)) {
    throw new HttpError(409, 'EVALUATION_EXISTS', '该会话已有评分卡；请人工复核，或先删除后再重新评估。');
  }
  const retryEvaluation = session.status === 'failed' && session.last_error_stage === 'evaluate';
  if (!['transcript_ready', 'review'].includes(session.status) && !retryEvaluation) {
    throw new HttpError(409, 'INVALID_STATE', '请先完成转写，再生成评估。');
  }
  const transcript = latestTranscript(db, session.id);
  if (!transcript) throw new HttpError(400, 'TRANSCRIPT_REQUIRED', '请先生成转录。');
  const rubricRow = db.prepare('SELECT * FROM rubrics WHERE id = ? AND tenant_id = ?').get(
    session.rubric_id,
    user.tenant_id,
  );
  const rubric = {
    name: rubricRow.name,
    version: rubricRow.version,
    competencies: parseJson(rubricRow.competencies_json, []),
  };
  let result;
  try {
    result = await evaluateTranscript({
      config,
      rubric,
      segments: transcript.segments,
    });
  } catch (error) {
    setSessionFailure(db, user, session.id, 'evaluate', error);
    throw error;
  }
  transaction(db, () => {
    const evaluationId = newId('eval');
    const timestamp = nowIso();
    const recommendation = result.recommendation === 'insufficient_evidence' ? 'insufficient_evidence' : 'none';
    db.prepare(
      `INSERT INTO evaluations (id, session_id, transcript_id, rubric_id, status, evaluator_version, summary, recommendation, human_final, created_at, updated_at)
       VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
    ).run(
      evaluationId,
      session.id,
      transcript.id,
      session.rubric_id,
      'draft',
      result.evaluator_version,
      result.summary || '',
      recommendation,
      0,
      timestamp,
      timestamp,
    );
    const insertItem = db.prepare(
      `INSERT INTO evaluation_items
       (id, evaluation_id, competency, title, score, human_score, confidence, evidence_json, missing_json, summary, human_note, reviewed, human_review_required, created_at, updated_at)
       VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
    );
    for (const item of result.items) {
      insertItem.run(
        newId('item'),
        evaluationId,
        item.competency,
        item.title,
        item.score ?? null,
        null,
        item.confidence ?? null,
        json(item.evidence || []),
        json(item.missing || []),
        item.summary || '',
        null,
        0,
        item.human_review_required === false ? 0 : 1,
        timestamp,
        timestamp,
      );
    }
    snapshotEvaluation(db, evaluationId, null);
    db.prepare(
      "UPDATE sessions SET status = 'review', last_error = NULL, last_error_stage = NULL, updated_at = ? WHERE id = ?",
    ).run(timestamp, session.id);
    audit(db, {
      tenantId: user.tenant_id,
      actorType: 'user',
      actorId: user.id,
      action: 'evaluation.created',
      entityType: 'session',
      entityId: session.id,
      metadata: { evaluator_version: result.evaluator_version, recommendation },
    });
    recordUsage(db, {
      tenantId: user.tenant_id,
      metric: 'llm_tokens',
      quantity: Number(result.usage?.prompt_tokens || 0) + Number(result.usage?.completion_tokens || 0),
      unit: 'token',
      source: 'evaluation',
      refType: 'session',
      refId: session.id,
      idempotencyKey: 'llm_mock:' + evaluationId,
      billable: 0,
      provider: result.usage?.provider || result.provider || config.llm.provider,
      providerCostUsd: Number(result.usage?.cost_usd || 0),
      metadata: {
        evaluation_id: evaluationId,
        prompt_tokens: Number(result.usage?.prompt_tokens || 0),
        completion_tokens: Number(result.usage?.completion_tokens || 0),
      },
    });
  });
  return getSessionDetail(db, config, user, session.id);
}

function snapshotEvaluation(db, evaluationId, actorId) {
  const evaluation = evaluationWithItems(db, evaluationId);
  if (!evaluation) return;
  const version =
    db
      .prepare('SELECT COALESCE(MAX(version), 0) + 1 AS v FROM evaluation_revisions WHERE evaluation_id = ?')
      .get(evaluationId).v;
  db.prepare(
    `INSERT INTO evaluation_revisions (id, evaluation_id, version, snapshot_json, created_by, created_at)
     VALUES (?,?,?,?,?,?)`,
  ).run(newId('rev'), evaluationId, version, json(evaluation), actorId, nowIso());
}

function evaluationForUser(db, user, evaluationId, { write = false } = {}) {
  const row = db
    .prepare(
      `SELECT e.*, s.tenant_id, s.id AS session_id, s.status AS session_status
       FROM evaluations e JOIN sessions s ON s.id = e.session_id
       WHERE e.id = ?`,
    )
    .get(evaluationId);
  if (!row) throw new HttpError(404, 'EVALUATION_NOT_FOUND', '评分卡不存在。');
  if (row.tenant_id !== user.tenant_id) throw new HttpError(404, 'EVALUATION_NOT_FOUND', '评分卡不存在。');
  const session = sessionRow(db, user.tenant_id, row.session_id);
  assertSessionAccess(user, session, { write, db });
  return { evaluationRow: row, session };
}

export function getEvaluation(db, user, evaluationId) {
  evaluationForUser(db, user, evaluationId);
  return evaluationWithItems(db, evaluationId);
}

export function updateEvaluationItem(db, user, evaluationId, itemId, input) {
  const { evaluationRow } = evaluationForUser(db, user, evaluationId, { write: true });
  if (evaluationRow.status !== 'draft') {
    throw new HttpError(409, 'EVALUATION_FINAL', '评分卡已提交，不能再修改。');
  }
  const item = db
    .prepare('SELECT * FROM evaluation_items WHERE id = ? AND evaluation_id = ?')
    .get(itemId, evaluationId);
  if (!item) throw new HttpError(404, 'ITEM_NOT_FOUND', '评分项不存在。');
  const patch = {};
  if (Object.hasOwn(input, 'human_score')) {
    if (input.human_score === null || input.human_score === '') {
      patch.human_score = null;
    } else {
      const score = Number(input.human_score);
      if (!Number.isInteger(score) || score < 1 || score > 5) {
        throw new HttpError(400, 'VALIDATION', '人工评分必须是 1–5 的整数，或留空表示证据不足。');
      }
      patch.human_score = score;
    }
  }
  if (Object.hasOwn(input, 'human_note')) {
    patch.human_note = input.human_note ? String(input.human_note).slice(0, 2000) : null;
  }
  if (Object.hasOwn(input, 'reviewed')) {
    patch.reviewed = input.reviewed ? 1 : 0;
  }
  if (Object.hasOwn(input, 'human_evidence_quote')) {
    const quote = String(input.human_evidence_quote || '').trim();
    if (quote) {
      const transcript = latestTranscript(db, evaluationRow.session_id);
      const segment = transcript.segments.find((s) => s.text.includes(quote));
      if (!segment) {
        throw new HttpError(400, 'EVIDENCE_NOT_FOUND', '人工证据必须能在当前转录中逐字定位。');
      }
      patch.evidence_json = json([
        {
          segment_id: segment.id,
          quote,
          start_ms: segment.start_ms,
          end_ms: segment.end_ms,
          speaker: segment.speaker,
          channel: segment.channel,
        },
      ]);
    }
  }
  const fields = Object.keys(patch);
  if (!fields.length) throw new HttpError(400, 'VALIDATION', '没有可更新的字段。');
  const timestamp = nowIso();
  const set = fields.map((field) => `${field} = ?`).join(', ');
  db.prepare(`UPDATE evaluation_items SET ${set}, updated_at = ? WHERE id = ?`).run(
    ...fields.map((field) => patch[field]),
    timestamp,
    itemId,
  );
  snapshotEvaluation(db, evaluationId, user.id);
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'evaluation.item_updated',
    entityType: 'session',
    entityId: evaluationRow.session_id,
    metadata: { item_id: itemId, fields },
  });
  return evaluationWithItems(db, evaluationId).items.find((i) => i.id === itemId);
}

export function submitEvaluation(db, user, evaluationId) {
  const { evaluationRow } = evaluationForUser(db, user, evaluationId, { write: true });
  if (evaluationRow.status !== 'draft') {
    throw new HttpError(409, 'EVALUATION_FINAL', '评分卡已提交。');
  }
  const items = db
    .prepare('SELECT * FROM evaluation_items WHERE evaluation_id = ?')
    .all(evaluationId);
  const pending = items.filter((item) => !item.reviewed);
  if (pending.length) {
    throw new HttpError(409, 'REVIEW_REQUIRED', `还有 ${pending.length} 个评分项未确认，不能提交。`);
  }
  const timestamp = nowIso();
  transaction(db, () => {
    db.prepare(
      "UPDATE evaluations SET status = 'submitted', human_final = 1, updated_at = ? WHERE id = ?",
    ).run(timestamp, evaluationId);
    db.prepare(
      "UPDATE sessions SET status = 'completed', last_error = NULL, last_error_stage = NULL, updated_at = ? WHERE id = ?",
    ).run(timestamp, evaluationRow.session_id);
    snapshotEvaluation(db, evaluationId, user.id);
    audit(db, {
      tenantId: user.tenant_id,
      actorType: 'user',
      actorId: user.id,
      action: 'evaluation.submitted',
      entityType: 'session',
      entityId: evaluationRow.session_id,
      metadata: { item_count: items.length },
    });
  });
  return evaluationWithItems(db, evaluationId);
}

export function manualComplete(db, config, user, sessionId, notes) {
  const session = sessionRow(db, user.tenant_id, sessionId);
  assertSessionAccess(user, session, { write: true, db });
  const transcript = latestTranscript(db, session.id);
  const evaluation = latestEvaluation(db, session.id);
  if (transcript || evaluation) {
    throw new HttpError(409, 'CONTENT_EXISTS', '已有转录或评估，不能转为无 AI 手动模式。');
  }
  if (!['awaiting_consent', 'manual', 'consent_revoked'].includes(session.status)) {
    throw new HttpError(409, 'INVALID_STATE', '当前状态不能完成手动记录。');
  }
  const timestamp = nowIso();
  db.prepare(
    "UPDATE sessions SET manual_notes = ?, status = 'completed', last_error = NULL, last_error_stage = NULL, updated_at = ? WHERE id = ?",
  ).run(String(notes || '').slice(0, 5000), timestamp, session.id);
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'session.manual_completed',
    entityType: 'session',
    entityId: session.id,
  });
  return getSessionDetail(db, config, user, session.id);
}

export function exportSession(db, user, sessionId, format = 'csv') {
  const session = sessionRow(db, user.tenant_id, sessionId);
  assertSessionAccess(user, session, { db });
  if (user.role === 'observer') throw new HttpError(403, 'READ_ONLY', '观察员不能导出评分卡。');
  const evaluation = latestEvaluation(db, session.id);
  if (!evaluation) throw new HttpError(404, 'EVALUATION_NOT_FOUND', '尚未生成评分卡。');
  const payload = {
    session: {
      id: session.id,
      title: session.title,
      candidate_name: session.candidate_name,
      job_title: session.job_title,
      interviewer_name: session.interviewer_name,
      status: session.status,
    },
    evaluation: {
      id: evaluation.id,
      status: evaluation.status,
      evaluator_version: evaluation.evaluator_version,
      summary: evaluation.summary,
      recommendation: evaluation.recommendation,
      human_final: evaluation.human_final,
      items: evaluation.items.map((item) => ({
        competency: item.competency,
        title: item.title,
        ai_score: item.score,
        human_score: item.human_score,
        confidence: item.confidence,
        evidence: item.evidence,
        missing: item.missing,
        summary: item.summary,
        human_note: item.human_note,
        reviewed: item.reviewed,
      })),
      exported_at: nowIso(),
    },
  };
  const base = safeFilename(`${session.title}-scorecard`);
  const result = {
    json: { filename: `${base}.json`, contentType: 'application/json; charset=utf-8', body: JSON.stringify(payload, null, 2) },
    csv: {
      filename: `${base}.csv`,
      contentType: 'text/csv; charset=utf-8',
      body: '\ufeff' + toCsv(evaluation.items),
    },
  };
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'scorecard.exported',
    entityType: 'session',
    entityId: session.id,
    metadata: { format, human_final: evaluation.human_final },
  });
  return result;
}

function safeFilename(value) {
  return String(value)
    .replace(/[\\/:*?"<>|]+/g, '_')
    .replace(/\s+/g, '_')
    .slice(0, 80);
}

function csvCell(value) {
  const text = value === null || value === undefined ? '' : String(value);
  return `"${text.replaceAll('"', '""')}"`;
}

function toCsv(items) {
  const headers = [
    'competency',
    'title',
    'ai_score',
    'human_score',
    'confidence',
    'evidence_quotes',
    'missing',
    'summary',
    'human_note',
    'reviewed',
  ];
  const rows = items.map((item) => [
    item.competency,
    item.title,
    item.score,
    item.human_score,
    item.confidence,
    (item.evidence || []).map((e) => e.quote).join(' | '),
    (item.missing || []).join(' | '),
    item.summary,
    item.human_note,
    item.reviewed,
  ]);
  return [headers, ...rows].map((row) => row.map(csvCell).join(',')).join('\r\n');
}

export function listAudit(db, user, { limit = 100, action, sessionId } = {}) {
  if (!['admin', 'auditor'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或审计员可以查看审计日志。');
  }
  const where = ['tenant_id = ?'];
  const params = [user.tenant_id];
  if (action) {
    where.push('action LIKE ?');
    params.push(`${String(action)}%`);
  }
  if (sessionId) {
    where.push('entity_id = ?');
    params.push(sessionId);
  }
  const rows = db
    .prepare(
      `SELECT * FROM audit_logs WHERE ${where.join(' AND ')}
       ORDER BY created_at DESC, rowid DESC LIMIT ?`,
    )
    .all(...params, Math.min(Number(limit) || 100, 500));
  return rows.map((row) => ({
    ...row,
    metadata: parseJson(row.metadata_json, {}),
  }));
}

export function exportAudit(db, user, { action } = {}) {
  if (!['admin', 'auditor'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或审计员可以导出审计日志。');
  }
  const rows = listAudit(db, user, { limit: 500, action });
  const lines = rows.map((row) => [
    row.created_at,
    row.action,
    row.actor_type,
    row.actor_id,
    row.entity_type,
    row.entity_id,
    row.tenant_id,
    JSON.stringify(row.metadata || {}),
  ].map(csvCell).join(','));
  audit(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'audit.exported',
    entityType: 'audit_log',
    entityId: null,
    metadata: { action_filter: action || null, rows: rows.length },
  });
  return {
    body: '\uFEFF' + ['time,action,actor_type,actor_id,entity_type,entity_id,tenant_id,metadata', ...lines].join('\r\n'),
    contentType: 'text/csv; charset=utf-8',
    filename: `interviewos-audit-${new Date().toISOString().slice(0, 10)}.csv`,
  };
}

export function listPlatformAudit(db, actor, { limit = 200, action, tenantId } = {}) {
  if (!actor.is_platform_admin) {
    throw new HttpError(403, 'FORBIDDEN', '只有平台管理员可以查看平台审计。');
  }
  const where = ['1 = 1'];
  const params = [];
  if (action) {
    where.push('action LIKE ?');
    params.push(`${String(action)}%`);
  }
  if (tenantId) {
    where.push('tenant_id = ?');
    params.push(tenantId);
  }
  return db
    .prepare(
      `SELECT * FROM audit_logs WHERE ${where.join(' AND ')} ORDER BY created_at DESC, rowid DESC LIMIT ?`,
    )
    .all(...params, Math.min(Number(limit) || 200, 500))
    .map((row) => ({ ...row, metadata: parseJson(row.metadata_json, {}) }));
}

export function getConfigInfo(config) {
  return {
    appName: config.appName,
    consentTextVersion: config.consentTextVersion,
    demoEndpoints: config.enableDemoEndpoints,
    external: describeExternalConfig(config),
    retention: config.retention,
  };
}

export function getSessionForUser(db, user, sessionId) {
  const session = sessionRow(db, user.tenant_id, sessionId);
  assertSessionAccess(user, session, { write: true, db });
  return session;
}

export function toPublicUser(row) {
  return publicUser(row);
}
