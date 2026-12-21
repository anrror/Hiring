import crypto from 'node:crypto';
import { newId } from './db.js';
import { HttpError, auditLog, nowIsoString, publicUser } from './services.js';
import { randomToken, sha256Hex, verifyPassword } from './security.js';
import { createSession } from './services.js';

function parseJson(value, fallback) {
  try {
    return value ? JSON.parse(value) : fallback;
  } catch {
    return fallback;
  }
}

function requireTenantAdmin(user) {
  if (!['admin'].includes(user.role) || user.is_platform_admin) {
    throw new HttpError(403, 'FORBIDDEN', '只有租户管理员可以执行此操作。');
  }
}

function canManage(user) {
  return ['admin', 'recruiter'].includes(user.role) && !user.is_platform_admin;
}

// ---------- Applicant consent (application entry privacy notice) ----------
export function publicJob(db, tenantIdOrSlug, jobId) {
  const tenant = db
    .prepare('SELECT * FROM tenants WHERE (id = ? OR slug = ?) LIMIT 1')
    .get(tenantIdOrSlug, tenantIdOrSlug);
  if (!tenant) throw new HttpError(404, 'TENANT_NOT_FOUND', '企业不存在。');
  const job = db
    .prepare("SELECT * FROM jobs WHERE id = ? AND tenant_id = ? AND status = 'recruiting'")
    .get(jobId, tenant.id);
  if (!job) throw new HttpError(404, 'JOB_NOT_FOUND', '职位不存在或不在招聘中。');
  return {
    tenant: { id: tenant.id, name: tenant.name, slug: tenant.slug },
    job: {
      id: job.id,
      title: job.title,
      dept: job.dept,
      location: job.location,
      headcount: job.headcount,
      salary_min: job.salary_min,
      salary_max: job.salary_max,
      jd: job.jd,
      requirements: parseJson(job.requirements_json, []),
    },
    consent_text_version: 'v1',
    privacy_notice:
      '你的申请信息仅用于本职位招聘评估；面试录制/转写/ AI 证据另行征得同意。你可以联系企业撤回申请与删除信息。',
  };
}

export function publicJobApply(db, tenantIdOrSlug, jobId, input = {}) {
  const view = publicJob(db, tenantIdOrSlug, jobId);
  const tenantId = view.tenant.id;
  const name = String(input.name || '').trim().slice(0, 120);
  if (!name) throw new HttpError(400, 'VALIDATION', '姓名必填。');
  const email = String(input.email || '').trim().toLowerCase();
  if (email && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) throw new HttpError(400, 'VALIDATION', '邮箱格式不正确。');
  if (!input.consent || input.consent !== 'granted') {
    throw new HttpError(400, 'CONSENT_REQUIRED_PUBLIC', '需要同意隐私告知后才能提交申请。');
  }
  const existing = email
    ? db.prepare('SELECT * FROM candidates WHERE tenant_id = ? AND lower(email) = lower(?)').get(tenantId, email)
    : null;
  let candidate = existing;
  const timestamp = nowIsoString();
  if (!candidate) {
    const candidateId = newId('cand');
    db.prepare(
      'INSERT INTO candidates (id, tenant_id, name, email, phone, source, resume_text, tags_json, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)',
    ).run(
      candidateId,
      tenantId,
      name,
      email || null,
      input.phone ? String(input.phone).slice(0, 40) : null,
      'careers_page',
      input.resume_text ? String(input.resume_text).slice(0, 20000) : null,
      '[]',
      null,
      timestamp,
      timestamp,
    );
    candidate = db.prepare('SELECT * FROM candidates WHERE id = ?').get(candidateId);
  }
  const duplicate = db
    .prepare('SELECT id FROM applications WHERE tenant_id = ? AND job_id = ? AND candidate_id = ?')
    .get(tenantId, jobId, candidate.id);
  if (duplicate) throw new HttpError(409, 'APPLICATION_EXISTS', '你已申请过该职位。');
  const applicationId = newId('app');
  db.prepare(
    'INSERT INTO applications (id, tenant_id, job_id, candidate_id, stage, source, notes, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)',
  ).run(applicationId, tenantId, jobId, candidate.id, 'new', 'careers_page', null, null, timestamp, timestamp);
  db.prepare(
    'INSERT INTO applicant_consents (id, tenant_id, application_id, candidate_id, text_version, status, ip, user_agent, created_at) VALUES (?,?,?,?,?,?,?,?,?)',
  ).run(newId('ac'), tenantId, applicationId, candidate.id, view.consent_text_version, 'granted', input.ip || null, input.userAgent || null, timestamp);
  auditLog(db, {
    tenantId,
    actorType: 'candidate',
    actorId: null,
    action: 'application.public_submitted',
    entityType: 'application',
    entityId: applicationId,
    metadata: { job_id: jobId, consent_text_version: view.consent_text_version },
  });
  return { application_id: applicationId, job: view.job.title, tenant: view.tenant.name, status: 'received' };
}

// ---------- Notifications (local outbox; no provider needed) ----------
export function listNotifications(db, user, { limit = 100 } = {}) {
  if (!canManage(user) && user.role !== 'auditor') throw new HttpError(403, 'FORBIDDEN', '当前角色不能查看通知。');
  return db
    .prepare('SELECT * FROM notifications WHERE tenant_id = ? ORDER BY created_at DESC LIMIT ?')
    .all(user.tenant_id, Math.min(Number(limit) || 100, 500));
}

export function queueNotification(db, user, { template, toEmail, subject, body, link, refType, refId }) {
  if (!canManage(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以创建通知。');
  const id = newId('ntf');
  db.prepare(
    'INSERT INTO notifications (id, tenant_id, channel, template, to_email, subject, body, link, status, ref_type, ref_id, created_by, created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)',
  ).run(
    id,
    user.tenant_id,
    'local_outbox',
    String(template || 'custom').slice(0, 60),
    toEmail ? String(toEmail).slice(0, 200) : null,
    String(subject || '通知').slice(0, 200),
    String(body || '').slice(0, 4000),
    link ? String(link).slice(0, 500) : null,
    'queued',
    refType || null,
    refId || null,
    user.id,
    nowIsoString(),
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'notification.queued',
    entityType: 'notification',
    entityId: id,
    metadata: { template, to_email: toEmail || null },
  });
  return db.prepare('SELECT * FROM notifications WHERE id = ?').get(id);
}

export function markNotificationSent(db, user, id) {
  if (!canManage(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以更新通知。');
  const row = db.prepare('SELECT * FROM notifications WHERE id = ? AND tenant_id = ?').get(id, user.tenant_id);
  if (!row) throw new HttpError(404, 'NOTIFICATION_NOT_FOUND', '通知不存在。');
  db.prepare("UPDATE notifications SET status = 'sent' WHERE id = ?").run(id);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'notification.marked_sent',
    entityType: 'notification',
    entityId: id,
  });
  return db.prepare('SELECT * FROM notifications WHERE id = ?').get(id);
}

// ---------- Self-hosted payments / ledger (no third-party gateway) ----------
export function createPaymentIntent(db, user, invoiceId, method = 'bank_transfer') {
  if (!canManage(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以发起付款。');
  const invoice = db.prepare('SELECT * FROM invoices WHERE id = ? AND tenant_id = ?').get(invoiceId, user.tenant_id);
  if (!invoice) throw new HttpError(404, 'INVOICE_NOT_FOUND', '发票不存在。');
  if (invoice.status !== 'open') throw new HttpError(409, 'INVALID_STATE', '只有未结发票可以发起付款。');
  const id = newId('payint');
  db.prepare(
    'INSERT INTO payment_intents (id, tenant_id, invoice_id, amount_cny, currency, status, method, created_by, created_at) VALUES (?,?,?,?,?,?,?,?,?)',
  ).run(id, user.tenant_id, invoiceId, invoice.total_cny, 'CNY', 'open', String(method || 'bank_transfer').slice(0, 40), user.id, nowIsoString());
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'payment.intent_created',
    entityType: 'invoice',
    entityId: invoiceId,
    metadata: { intent_id: id, method: method || 'bank_transfer' },
  });
  return db.prepare('SELECT * FROM payment_intents WHERE id = ?').get(id);
}

export function confirmPayment(db, user, intentId, input = {}) {
  // Self-hosted ledger confirmation is an internal finance action; require tenant admin.
  requireTenantAdmin(user);
  const intent = db.prepare('SELECT * FROM payment_intents WHERE id = ? AND tenant_id = ?').get(intentId, user.tenant_id);
  if (!intent) throw new HttpError(404, 'PAYMENT_INTENT_NOT_FOUND', '付款意图不存在。');
  if (intent.status !== 'open') throw new HttpError(409, 'INVALID_STATE', '该付款意图已确认或已取消。');
  const invoice = db.prepare('SELECT * FROM invoices WHERE id = ? AND tenant_id = ?').get(intent.invoice_id, user.tenant_id);
  if (!invoice) throw new HttpError(404, 'INVOICE_NOT_FOUND', '发票不存在。');
  const timestamp = nowIsoString();
  const paymentId = newId('pay');
  db.exec('BEGIN');
  try {
    db.prepare(
      'INSERT INTO payments (id, tenant_id, invoice_id, intent_id, amount_cny, method, status, reference, created_by, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)',
    ).run(paymentId, intent.tenant_id, intent.invoice_id, intentId, intent.amount_cny, intent.method, 'succeeded', input.reference ? String(input.reference).slice(0, 200) : null, user.id, timestamp);
    db.prepare("UPDATE payment_intents SET status = 'confirmed', reference = ?, confirmed_at = ? WHERE id = ?").run(
      input.reference ? String(input.reference).slice(0, 200) : null,
      timestamp,
      intentId,
    );
    db.prepare("UPDATE invoices SET status = 'paid', paid_at = ?, payment_ref = ? WHERE id = ?").run(
      timestamp,
      input.reference ? String(input.reference).slice(0, 200) : `payment:${paymentId}`,
      intent.invoice_id,
    );
    db.prepare(
      'INSERT INTO ledger_entries (id, tenant_id, entry_type, amount_cny, direction, reference, metadata_json, created_at) VALUES (?,?,?,?,?,?,?,?)',
    ).run(newId('led'), intent.tenant_id, 'payment', intent.amount_cny, 'credit', paymentId, JSON.stringify({ invoice_id: intent.invoice_id }), timestamp);
    auditLog(db, {
      tenantId: intent.tenant_id,
      actorType: 'user',
      actorId: user.id,
      action: 'payment.confirmed',
      entityType: 'invoice',
      entityId: intent.invoice_id,
      metadata: { payment_id: paymentId, amount_cny: intent.amount_cny, reference: input.reference || null },
    });
    db.exec('COMMIT');
  } catch (error) {
    db.exec('ROLLBACK');
    throw error;
  }
  return { payment: db.prepare('SELECT * FROM payments WHERE id = ?').get(paymentId), invoice: db.prepare('SELECT * FROM invoices WHERE id = ?').get(intent.invoice_id) };
}

export function refundPayment(db, user, paymentId, input = {}) {
  requireTenantAdmin(user);
  const payment = db.prepare('SELECT * FROM payments WHERE id = ? AND tenant_id = ?').get(paymentId, user.tenant_id);
  if (!payment) throw new HttpError(404, 'PAYMENT_NOT_FOUND', '付款记录不存在。');
  const amount = Number(input.amount_cny || payment.amount_cny);
  if (!Number.isFinite(amount) || amount <= 0 || amount > payment.amount_cny) throw new HttpError(400, 'VALIDATION', '退款金额不合法。');
  const timestamp = nowIsoString();
  const id = newId('refund');
  db.exec('BEGIN');
  try {
    db.prepare('INSERT INTO refunds (id, tenant_id, payment_id, amount_cny, reason, created_by, created_at) VALUES (?,?,?,?,?,?,?)').run(
      id,
      user.tenant_id,
      paymentId,
      amount,
      input.reason ? String(input.reason).slice(0, 500) : null,
      user.id,
      timestamp,
    );
    db.prepare(
      'INSERT INTO ledger_entries (id, tenant_id, entry_type, amount_cny, direction, reference, metadata_json, created_at) VALUES (?,?,?,?,?,?,?,?)',
    ).run(newId('led'), user.tenant_id, 'refund', amount, 'debit', paymentId, JSON.stringify({ reason: input.reason || null }), timestamp);
    auditLog(db, {
      tenantId: user.tenant_id,
      actorType: 'user',
      actorId: user.id,
      action: 'payment.refunded',
      entityType: 'payment',
      entityId: paymentId,
      metadata: { refund_id: id, amount_cny: amount },
    });
    db.exec('COMMIT');
  } catch (error) {
    db.exec('ROLLBACK');
    throw error;
  }
  return db.prepare('SELECT * FROM refunds WHERE id = ?').get(id);
}

export function listPaymentsAndLedger(db, user) {
  if (!canManage(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以查看付款与账本。');
  return {
    intents: db.prepare('SELECT * FROM payment_intents WHERE tenant_id = ? ORDER BY created_at DESC').all(user.tenant_id),
    payments: db.prepare('SELECT * FROM payments WHERE tenant_id = ? ORDER BY created_at DESC').all(user.tenant_id),
    refunds: db.prepare('SELECT * FROM refunds WHERE tenant_id = ? ORDER BY created_at DESC').all(user.tenant_id),
    ledger: db.prepare('SELECT * FROM ledger_entries WHERE tenant_id = ? ORDER BY created_at DESC').all(user.tenant_id),
  };
}

// ---------- Self-hosted OIDC (authorization code; no external IdP) ----------
function oidcBaseUrl(config) {
  return config.publicBaseUrl;
}

export function listOidcClients(db, user) {
  requireTenantAdmin(user);
  return db
    .prepare('SELECT id, tenant_id, client_id, redirect_uris, active, created_at FROM oidc_clients WHERE tenant_id = ? ORDER BY created_at DESC')
    .all(user.tenant_id)
    .map((row) => ({ ...row, redirect_uris: parseJson(row.redirect_uris, []), active: Boolean(row.active) }));
}

export function createOidcClient(db, user, input = {}) {
  requireTenantAdmin(user);
  const redirectUris = (Array.isArray(input.redirect_uris) ? input.redirect_uris : [])
    .map((uri) => String(uri).trim())
    .filter((uri) => /^https?:\/\//.test(uri))
    .slice(0, 10);
  if (!redirectUris.length) throw new HttpError(400, 'VALIDATION', '至少一个 http(s) redirect_uri。');
  const clientId = `ios_${randomToken(12)}`;
  const secret = randomToken(24);
  const id = newId('oidc');
  db.prepare('INSERT INTO oidc_clients (id, tenant_id, client_id, client_secret_hash, redirect_uris, active, created_at) VALUES (?,?,?,?,?,1,?)').run(
    id,
    user.tenant_id,
    clientId,
    sha256Hex(secret),
    JSON.stringify(redirectUris),
    nowIsoString(),
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'oidc.client_created',
    entityType: 'oidc_client',
    entityId: id,
    metadata: { client_id: clientId },
  });
  return { id, client_id: clientId, client_secret: secret, redirect_uris: redirectUris, warning: 'client_secret 只显示一次，请立即保存。' };
}

export function authorizeOidc(db, config, params) {
  const client = db.prepare('SELECT * FROM oidc_clients WHERE client_id = ? AND active = 1').get(String(params.client_id || ''));
  if (!client) throw new HttpError(400, 'OIDC_CLIENT_INVALID', 'client_id 不存在或已停用。');
  const redirectUris = parseJson(client.redirect_uris, []);
  if (!redirectUris.includes(params.redirect_uri)) throw new HttpError(400, 'OIDC_REDIRECT_INVALID', 'redirect_uri 未登记。');
  if (params.response_type !== 'code') throw new HttpError(400, 'OIDC_RESPONSE_TYPE', '仅支持 authorization code。');
  if (!['openid', 'profile', 'email'].some((scope) => String(params.scope || '').split(' ').includes(scope))) {
    throw new HttpError(400, 'OIDC_SCOPE', 'scope 必须包含 openid/profile/email 之一。');
  }
  const tenant = db.prepare('SELECT * FROM tenants WHERE id = ?').get(client.tenant_id);
  return {
    client_id: client.client_id,
    redirect_uri: params.redirect_uri,
    scope: String(params.scope || 'openid profile email'),
    state: params.state || null,
    nonce: params.nonce || null,
    tenant: { id: tenant.id, name: tenant.name },
    login_action: `${oidcBaseUrl(config)}/api/oidc/authorize`,
  };
}

export function issueOidcCode(db, config, user, params) {
  const client = db.prepare('SELECT * FROM oidc_clients WHERE client_id = ? AND active = 1').get(String(params.client_id || ''));
  if (!client) throw new HttpError(400, 'OIDC_CLIENT_INVALID', 'client_id 不存在或已停用。');
  if (client.tenant_id !== user.tenant_id) throw new HttpError(403, 'OIDC_TENANT_MISMATCH', '当前账号不属于该 client 的租户。');
  const redirectUris = parseJson(client.redirect_uris, []);
  if (!redirectUris.includes(params.redirect_uri)) throw new HttpError(400, 'OIDC_REDIRECT_INVALID', 'redirect_uri 未登记。');
  const code = randomToken(24);
  const expiresAt = new Date(Date.now() + 5 * 60_000).toISOString();
  db.prepare('INSERT INTO oidc_codes (code, client_id, user_id, redirect_uri, nonce, expires_at, used, created_at) VALUES (?,?,?,?,?,?,0,?)').run(
    sha256Hex(code),
    client.client_id,
    user.id,
    params.redirect_uri,
    params.nonce || null,
    expiresAt,
    nowIsoString(),
  );
  auditLog(db, {
    tenantId: client.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'oidc.code_issued',
    entityType: 'oidc_client',
    entityId: client.id,
    metadata: { client_id: client.client_id },
  });
  return { code, state: params.state || null, redirect_uri: params.redirect_uri };
}

export function exchangeOidcCode(db, input = {}) {
  const client = db.prepare('SELECT * FROM oidc_clients WHERE client_id = ? AND active = 1').get(String(input.client_id || ''));
  if (!client) throw new HttpError(400, 'OIDC_CLIENT_INVALID', 'client_id 不存在或已停用。');
  const basic = `Basic ${Buffer.from(`${client.client_id}:`).toString('base64')}`;
  void basic;
  if (!input.client_secret || sha256Hex(String(input.client_secret)) !== client.client_secret_hash) {
    throw new HttpError(400, 'OIDC_SECRET_INVALID', 'client_secret 不正确。');
  }
  const row = db.prepare('SELECT * FROM oidc_codes WHERE code = ? AND client_id = ?').get(sha256Hex(String(input.code || '')), client.client_id);
  if (!row) throw new HttpError(400, 'OIDC_CODE_INVALID', 'code 无效。');
  if (row.used) throw new HttpError(400, 'OIDC_CODE_USED', 'code 已使用。');
  if (new Date(row.expires_at).getTime() < Date.now()) throw new HttpError(400, 'OIDC_CODE_EXPIRED', 'code 已过期。');
  if (row.redirect_uri !== input.redirect_uri) throw new HttpError(400, 'OIDC_REDIRECT_INVALID', 'redirect_uri 不一致。');
  db.prepare('UPDATE oidc_codes SET used = 1 WHERE code = ?').run(row.code);
  const user = db.prepare('SELECT u.*, t.name AS tenant_name FROM users u JOIN tenants t ON t.id = u.tenant_id WHERE u.id = ?').get(row.user_id);
  if (!user) throw new HttpError(400, 'OIDC_USER_INVALID', '用户不存在。');
  const accessToken = randomToken(24);
  const expiresAt = new Date(Date.now() + 3600_000).toISOString();
  db.prepare('INSERT INTO auth_sessions (token_hash, user_id, expires_at, created_at) VALUES (?,?,?,?)').run(
    sha256Hex(accessToken),
    user.id,
    expiresAt,
    nowIsoString(),
  );
  return {
    access_token: accessToken,
    token_type: 'Bearer',
    expires_in: 3600,
    id_token: randomToken(24),
    nonce: row.nonce,
    user: publicUser(user),
  };
}

export function oidcJwks() {
  return { keys: [] };
}

// ---------- SCIM-like directory (self-hosted, token protected) ----------
export function ensureScimToken(db, user) {
  requireTenantAdmin(user);
  const existing = db.prepare('SELECT * FROM scim_tokens WHERE tenant_id = ? AND active = 1').get(user.tenant_id);
  if (existing) return { tenant_id: user.tenant_id, token: null, note: '已存在；出于安全不再显示明文，请重新生成。' };
  const token = `ios_scim_${randomToken(24)}`;
  db.prepare('INSERT INTO scim_tokens (tenant_id, token_hash, active, created_at) VALUES (?,?,1,?)').run(user.tenant_id, sha256Hex(token), nowIsoString());
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'scim.token_created',
    entityType: 'scim',
    entityId: user.tenant_id,
  });
  return { tenant_id: user.tenant_id, token };
}

export function rotateScimToken(db, user) {
  requireTenantAdmin(user);
  const token = `ios_scim_${randomToken(24)}`;
  db.prepare(
    'INSERT INTO scim_tokens (tenant_id, token_hash, active, created_at) VALUES (?,?,1,?) ON CONFLICT(tenant_id) DO UPDATE SET token_hash = excluded.token_hash, active = 1, created_at = excluded.created_at',
  ).run(user.tenant_id, sha256Hex(token), nowIsoString());
  return { token };
}

export function authenticateScim(db, token) {
  if (!token) return null;
  return db.prepare('SELECT * FROM scim_tokens WHERE token_hash = ? AND active = 1').get(sha256Hex(token)) || null;
}

export function scimListUsers(db, tenantId) {
  return db
    .prepare('SELECT id, email, name, role, active FROM users WHERE tenant_id = ? ORDER BY email ASC')
    .all(tenantId)
    .map((user) => ({
      externalId: user.id,
      userName: user.email,
      name: { formatted: user.name },
      active: Boolean(user.active),
      roles: [{ value: user.role }],
    }));
}

export function scimCreateUser(db, tenantId, input = {}) {
  const email = String(input.userName || input.emails?.[0]?.value || '').trim().toLowerCase();
  const name = String(input.name?.formatted || input.displayName || email).slice(0, 120);
  if (!email) throw new HttpError(400, 'VALIDATION', 'userName 必填。');
  const existing = db.prepare('SELECT * FROM users WHERE tenant_id = ? AND lower(email) = lower(?)').get(tenantId, email);
  if (existing) throw new HttpError(409, 'SCIM_USER_EXISTS', '用户已存在。');
  const role = ['admin', 'recruiter', 'interviewer', 'observer', 'auditor'].includes(input.roles?.[0]?.value) ? input.roles[0].value : 'recruiter';
  // SCIM-created users have no password until invited/reset; store a random unusable password hash.
  const unusable = `scrypt$${'00'.repeat(16)}$${'00'.repeat(64)}`;
  const id = newId('scimuser');
  db.prepare('INSERT INTO users (id, tenant_id, email, name, role, password_hash, active, created_at) VALUES (?,?,?,?,?,?,1,?)').run(id, tenantId, email, name, role, unusable, nowIsoString());
  auditLog(db, {
    tenantId,
    actorType: 'scim',
    actorId: null,
    action: 'scim.user_created',
    entityType: 'user',
    entityId: id,
    metadata: { email, role },
  });
  return { externalId: id, userName: email, name: { formatted: name }, active: true, roles: [{ value: role }] };
}

// ---------- Local outbox preview of consent / interview links ----------
export function buildInterviewInvite(db, user, applicationId, baseUrl) {
  if (!canManage(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以创建面试邀请。');
  const application = db
    .prepare(
      `SELECT a.*, c.name AS candidate_name, c.email AS candidate_email, j.title AS job_title, j.rubric_id
       FROM applications a JOIN candidates c ON c.id = a.candidate_id JOIN jobs j ON j.id = a.job_id
       WHERE a.id = ? AND a.tenant_id = ?`,
    )
    .get(applicationId, user.tenant_id);
  if (!application) throw new HttpError(404, 'APPLICATION_NOT_FOUND', '申请不存在。');
  const rubricId = application.rubric_id;
  if (!rubricId) throw new HttpError(400, 'RUBRIC_REQUIRED', '请先为职位绑定评分标准。');
  const session = createSession(db, { publicBaseUrl: baseUrl, consentTtlDays: 7, demoPassword: 'x' }, user, {
    candidate_name: application.candidate_name,
    candidate_email: application.candidate_email || undefined,
    job_title: application.job_title,
    mode: 'video',
    rubric_id: rubricId,
  });
  const notification = queueNotification(db, user, {
    template: 'interview_consent_link',
    toEmail: application.candidate_email,
    subject: `面试邀请：${application.job_title}`,
    body: `请先阅读并完成候选人知情同意，然后再进行面试：${session.candidate_link}`,
    link: session.candidate_link,
    refType: 'session',
    refId: session.id,
  });
  return { session_id: session.id, candidate_link: session.candidate_link, notification };
}
