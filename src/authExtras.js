import crypto from 'node:crypto';
import { newId } from './db.js';
import { HttpError, auditLog, nowIsoString } from './services.js';
import { randomToken, sha256Hex } from './security.js';
import { base32Encode, totpCode, verifyTotp } from './totp.js';

export function generateYubikeySecret() {
  return randomToken(20);
}

export function beginMfaEnrollment(db, user) {
  const secret = base32Encode(crypto.randomBytes(20));
  db.prepare('UPDATE users SET mfa_secret = ?, mfa_enabled = 0 WHERE id = ?').run(secret, user.id);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'auth.mfa_enrollment_started',
    entityType: 'user',
    entityId: user.id,
  });
  return { secret, otpauth_url: `otpauth://totp/InterviewOS:${encodeURIComponent(user.email)}?secret=${secret}&issuer=InterviewOS` };
}

export function confirmMfaEnrollment(db, user, code) {
  const row = db.prepare('SELECT mfa_secret FROM users WHERE id = ?').get(user.id);
  if (!row?.mfa_secret) throw new HttpError(400, 'MFA_NOT_STARTED', '请先开始 MFA 设置。');
  if (!verifyTotp(row.mfa_secret, code)) throw new HttpError(400, 'MFA_CODE_INVALID', '验证码不正确。');
  db.prepare('UPDATE users SET mfa_enabled = 1 WHERE id = ?').run(user.id);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'auth.mfa_enabled',
    entityType: 'user',
    entityId: user.id,
  });
  return { enabled: true };
}

export function disableMfa(db, user) {
  db.prepare('UPDATE users SET mfa_enabled = 0, mfa_secret = NULL WHERE id = ?').run(user.id);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'auth.mfa_disabled',
    entityType: 'user',
    entityId: user.id,
  });
  return { enabled: false };
}

export function mfaStatus(db, user) {
  const row = db.prepare('SELECT mfa_enabled FROM users WHERE id = ?').get(user.id);
  return { enabled: Boolean(row?.mfa_enabled) };
}

// ---- API keys (tenant-scoped, scoped, hashed at rest) ----
export const API_SCOPES = ['jobs:read', 'jobs:write', 'applications:read', 'applications:write', 'offers:read', 'offers:write', 'audit:read'];

export function listApiKeys(db, user) {
  if (!['admin', 'recruiter'].includes(user.role)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以管理 API Key。');
  return db
    .prepare('SELECT id, name, prefix, scopes_json, active, last_used_at, created_at, revoked_at FROM api_keys WHERE tenant_id = ? ORDER BY created_at DESC')
    .all(user.tenant_id)
    .map((row) => ({ ...row, scopes: JSON.parse(row.scopes_json || '[]'), active: Boolean(row.active) }));
}

export function createApiKey(db, user, input) {
  if (!['admin', 'recruiter'].includes(user.role)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以创建 API Key。');
  const name = String(input.name || '').trim().slice(0, 100);
  if (!name) throw new HttpError(400, 'VALIDATION', 'API Key 名称必填。');
  const scopes = (Array.isArray(input.scopes) ? input.scopes : []).filter((scope) => API_SCOPES.includes(scope));
  if (!scopes.length) throw new HttpError(400, 'VALIDATION', `至少选择一个 scope：${API_SCOPES.join(', ')}`);
  const raw = `ios_${randomToken(24)}`;
  const prefix = raw.slice(0, 12);
  const id = newId('key');
  db.prepare(
    'INSERT INTO api_keys (id, tenant_id, name, prefix, key_hash, scopes_json, active, created_by, created_at) VALUES (?,?,?,?,?,?,1,?,?)',
  ).run(id, user.tenant_id, name, prefix, sha256Hex(raw), JSON.stringify(scopes), user.id, nowIsoString());
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'api_key.created',
    entityType: 'api_key',
    entityId: id,
    metadata: { name, scopes },
  });
  return { id, name, scopes, key: raw, prefix, warning: 'This key is shown once. Store it securely.' };
}

export function revokeApiKey(db, user, keyId) {
  if (!['admin', 'recruiter'].includes(user.role)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以撤销 API Key。');
  const row = db.prepare('SELECT * FROM api_keys WHERE id = ? AND tenant_id = ?').get(keyId, user.tenant_id);
  if (!row) throw new HttpError(404, 'API_KEY_NOT_FOUND', 'API Key 不存在。');
  db.prepare('UPDATE api_keys SET active = 0, revoked_at = ? WHERE id = ?').run(nowIsoString(), keyId);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'api_key.revoked',
    entityType: 'api_key',
    entityId: keyId,
  });
  return { revoked: true };
}

export function authenticateApiKey(db, rawKey) {
  if (!rawKey) return null;
  const row = db
    .prepare(
      `SELECT k.*, u.id AS owner_id, u.name AS owner_name, u.role AS owner_role
       FROM api_keys k JOIN users u ON u.id = k.created_by
       WHERE k.key_hash = ? AND k.active = 1`,
    )
    .get(sha256Hex(rawKey));
  if (!row) return null;
  db.prepare('UPDATE api_keys SET last_used_at = ? WHERE id = ?').run(nowIsoString(), row.id);
  return {
    id: row.owner_id,
    tenant_id: row.tenant_id,
    name: row.owner_name || 'API Key',
    role: row.owner_role || 'admin',
    is_platform_admin: 0,
    api_key_id: row.id,
    scopes: JSON.parse(row.scopes_json || '[]'),
  };
}

// ---- SSO configuration (OIDC reserved; no fake login) ----
export function getSsoStatus(db, user) {
  if (!['admin'].includes(user.role)) throw new HttpError(403, 'FORBIDDEN', '只有租户管理员可以查看 SSO 设置。');
  const row = db.prepare('SELECT sso_json FROM tenant_settings WHERE tenant_id = ?').get(user.tenant_id);
  const sso = JSON.parse(row?.sso_json || '{}');
  return {
    configured: Boolean(sso.issuer && sso.client_id && sso.client_secret),
    provider: sso.provider || null,
    issuer: sso.issuer || null,
    client_id: sso.client_id || null,
    scim_enabled: Boolean(sso.scim_enabled),
    enforced: Boolean(sso.enforced),
    required_env: ['SSO_ISSUER', 'SSO_CLIENT_ID', 'SSO_CLIENT_SECRET', 'SSO_REDIRECT_URI'],
  };
}

export function updateSsoConfig(db, user, input) {
  if (!['admin'].includes(user.role)) throw new HttpError(403, 'FORBIDDEN', '只有租户管理员可以更新 SSO 设置。');
  const row = db.prepare('SELECT sso_json FROM tenant_settings WHERE tenant_id = ?').get(user.tenant_id);
  const current = JSON.parse(row?.sso_json || '{}');
  const next = {
    ...current,
    provider: input.provider !== undefined ? String(input.provider).slice(0, 40) : current.provider,
    issuer: input.issuer !== undefined ? String(input.issuer).slice(0, 300) : current.issuer,
    client_id: input.client_id !== undefined ? String(input.client_id).slice(0, 200) : current.client_id,
    enforced: input.enforced !== undefined ? Boolean(input.enforced) : Boolean(current.enforced),
    scim_enabled: input.scim_enabled !== undefined ? Boolean(input.scim_enabled) : Boolean(current.scim_enabled),
  };
  db.prepare(
    'INSERT INTO tenant_settings (tenant_id, sso_json, updated_at) VALUES (?,?,?) ON CONFLICT(tenant_id) DO UPDATE SET sso_json = excluded.sso_json, updated_at = excluded.updated_at',
  ).run(user.tenant_id, JSON.stringify(next), nowIsoString());
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'tenant.sso_updated',
    entityType: 'tenant',
    entityId: user.tenant_id,
    metadata: { provider: next.provider || null, enforced: next.enforced },
  });
  return getSsoStatus(db, user);
}
