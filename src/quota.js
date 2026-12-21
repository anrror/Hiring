import { periodUsage, currentCycle, getTenantSettings } from './credits.js';

/**
 * Enforcement guard for AI operations. Throws a 402-like error when the tenant
 * is in hard mode and has no remaining AI hours. Soft mode never blocks.
 */
export function assertAiQuota(db, tenantId) {
  const subscription = db
    .prepare('SELECT s.*, p.name AS plan_name FROM subscriptions s JOIN plans p ON p.id = s.plan_id WHERE s.tenant_id = ?')
    .get(tenantId);
  if (!subscription) return { allowed: true, mode: 'none' };
  const settings = getTenantSettings(db, tenantId);
  const { start, end } = currentCycle();
  const used = periodUsage(db, tenantId, start, end);
  const remaining = Math.max(0, Number(subscription.ai_hours) - used);
  if (settings.quota_enforcement === 'hard' && remaining <= 0) {
    const error = new Error(
      `AI 小时额度已用完（${used}/${subscription.ai_hours}）。请升级套餐/购买 AI 小时，或由租户管理员改为软限额。`,
    );
    error.name = 'BillingError';
    error.status = 402;
    error.code = 'AI_QUOTA_EXCEEDED';
    throw error;
  }
  return { allowed: true, mode: settings.quota_enforcement, used, remaining };
}

export { assertAiQuota as ensureAiQuota };
