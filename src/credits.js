import { newId } from './db.js';
import { auditLog, nowIsoString } from './services.js';
import { recordUsage } from './usageStore.js';

export class BillingError extends Error {
  constructor(status, code, message) {
    super(message);
    this.name = 'BillingError';
    this.status = status;
    this.code = code;
  }
}

const PLAN_PRICES = {
  'plan-ai-team': { annual: 39800, seats: 10, ai_hours: 300 },
  'plan-ai-business': { annual: 99800, seats: 25, ai_hours: 1000 },
  'plan-ai-enterprise': { annual: 250000, seats: 50, ai_hours: 3000 },
  'plan-suite-starter': { annual: 19800, seats: 5, ai_hours: 100 },
  'plan-suite-team': { annual: 69800, seats: 15, ai_hours: 500 },
  'plan-suite-business': { annual: 169800, seats: 40, ai_hours: 2000 },
  'plan-suite-enterprise': { annual: 400000, seats: 100, ai_hours: 5000 },
};

const OVERAGE_AI_HOUR = 120;
const EXTRA_SEAT = 1800;
const SEAT_ROLES = ['admin', 'recruiter', 'interviewer'];

function parseJson(value, fallback) {
  try {
    return value ? JSON.parse(value) : fallback;
  } catch {
    return fallback;
  }
}

export function currentCycle(now = new Date()) {
  const start = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1));
  const end = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1));
  return { start: start.toISOString(), end: end.toISOString() };
}

export function periodUsage(db, tenantId, start, end) {
  const row = db
    .prepare(
      `SELECT COALESCE(SUM(quantity),0) AS qty FROM usage_events
       WHERE tenant_id = ? AND metric = 'ai_hours' AND billable = 1 AND occurred_at >= ? AND occurred_at < ?`,
    )
    .get(tenantId, start, end);
  return Number(row?.qty || 0);
}

export function tenantSettings(db, tenantId) {
  return db
    .prepare(
      `INSERT OR IGNORE INTO tenant_settings (tenant_id, quota_enforcement, sso_json, branding_json, updated_at)
       VALUES (?, 'soft', '{}', '{}', ?)`,
    )
    .run(tenantId, nowIsoString());
}

export function getTenantSettings(db, tenantId) {
  tenantSettings(db, tenantId);
  const row = db.prepare('SELECT * FROM tenant_settings WHERE tenant_id = ?').get(tenantId);
  return {
    ...row,
    sso: parseJson(row.sso_json, {}),
    branding: parseJson(row.branding_json, {}),
  };
}

export function updateTenantSettings(db, user, input) {
  if (!['admin'].includes(user.role)) {
    throw new BillingError(403, 'FORBIDDEN', '只有租户管理员可以更新租户设置（含限额策略）。');
  }
  tenantSettings(db, user.tenant_id);
  const existing = getTenantSettings(db, user.tenant_id);
  const enforcement = ['soft', 'hard'].includes(input.quota_enforcement) ? input.quota_enforcement : existing.quota_enforcement;
  const sso = input.sso === undefined ? existing.sso : { ...existing.sso, ...input.sso };
  const branding = input.branding === undefined ? existing.branding : { ...existing.branding, ...input.branding };
  db.prepare(
    'UPDATE tenant_settings SET quota_enforcement = ?, sso_json = ?, branding_json = ?, updated_at = ? WHERE tenant_id = ?',
  ).run(enforcement, JSON.stringify(sso), JSON.stringify(branding), nowIsoString(), user.tenant_id);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'tenant.settings_updated',
    entityType: 'tenant',
    entityId: user.tenant_id,
    metadata: { quota_enforcement: enforcement },
  });
  return getTenantSettings(db, user.tenant_id);
}

/**
 * Enforce the AI-hour quota before an AI operation consumes it.
 * soft: allow but warn; hard: block when remaining <= 0.
 */
export function assertAiQuota(db, tenantId, neededHours = 0) {
  const subscription = db
    .prepare('SELECT s.*, p.name AS plan_name FROM subscriptions s JOIN plans p ON p.id = s.plan_id WHERE s.tenant_id = ?')
    .get(tenantId);
  if (!subscription) return { allowed: true, mode: 'none', remaining: null };
  const settings = getTenantSettings(db, tenantId);
  const { start, end } = currentCycle();
  const used = periodUsage(db, tenantId, start, end);
  const remaining = Math.max(0, Number(subscription.ai_hours) - used);
  if (settings.quota_enforcement === 'hard' && remaining <= 0) {
    throw new BillingError(
      402,
      'AI_QUOTA_EXCEEDED',
      `本周期 AI 小时额度已用完（${used}/${subscription.ai_hours}）。请升级套餐/购买 AI 小时，或由租户管理员改为软限额。`,
    );
  }
  return { allowed: true, mode: settings.quota_enforcement, remaining, used, limit: subscription.ai_hours };
}

export function invoiceLinesForTenant(db, tenantId, start, end) {
  const subscription = db
    .prepare('SELECT s.*, p.name AS plan_name, p.price_cny FROM subscriptions s JOIN plans p ON p.id = s.plan_id WHERE s.tenant_id = ?')
    .get(tenantId);
  if (!subscription) return { subscription: null, lines: [] };
  const plan = PLAN_PRICES[subscription.plan_id] || { annual: subscription.price_cny, ai_hours: subscription.ai_hours };
  const annual = Number(subscription.price_cny || plan.annual || 0);
  const monthly = annual / 12;
  const usedHours = periodUsage(db, tenantId, start, end);
  const lines = [
    {
      kind: 'subscription',
      description: `${subscription.plan_name}（月摊）`,
      quantity: 1,
      unit_price_cny: Number(monthly.toFixed(2)),
      amount_cny: Number(monthly.toFixed(2)),
    },
  ];
  if (usedHours > subscription.ai_hours) {
    const over = usedHours - Number(subscription.ai_hours);
    lines.push({
      kind: 'overage_ai_hours',
      description: `AI 小时超额（${usedHours.toFixed(1)}/${subscription.ai_hours}）`,
      quantity: Number(over.toFixed(1)),
      unit_price_cny: OVERAGE_AI_HOUR,
      amount_cny: Number((over * OVERAGE_AI_HOUR).toFixed(2)),
    });
  }
  return { subscription, lines, usedHours };
}

export function createCurrentInvoice(db, actor, tenantId) {
  if (!actor.is_platform_admin) throw new BillingError(403, 'FORBIDDEN', '仅平台管理员可以生成账单。');
  const { start, end } = currentCycle();
  const existing = db
    .prepare('SELECT * FROM invoices WHERE tenant_id = ? AND period_start = ? AND period_end = ?')
    .get(tenantId, start, end);
  if (existing) return invoiceDetail(db, existing.id);
  const { lines } = invoiceLinesForTenant(db, tenantId, start, end);
  if (!lines.length) throw new BillingError(400, 'VALIDATION', '租户没有订阅，无法生成账单。');
  const subtotal = lines.reduce((sum, line) => sum + Number(line.amount_cny || 0), 0);
  const tax = Number((subtotal * 0.06).toFixed(2));
  const id = newId('inv');
  const timestamp = nowIsoString();
  db.exec('BEGIN');
  try {
    db.prepare(
      `INSERT INTO invoices (id, tenant_id, period_start, period_end, subtotal_cny, tax_cny, total_cny, status, issued_at, due_at, created_by, created_at)
       VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
    ).run(id, tenantId, start, end, subtotal, tax, Number((subtotal + tax).toFixed(2)), 'open', timestamp, null, actor.id, timestamp);
    const insertLine = db.prepare(
      'INSERT INTO invoice_lines (id, invoice_id, kind, description, quantity, unit_price_cny, amount_cny) VALUES (?,?,?,?,?,?,?)',
    );
    for (const line of lines) {
      insertLine.run(newId('line'), id, line.kind, line.description, line.quantity, line.unit_price_cny, line.amount_cny);
    }
    auditLog(db, {
      tenantId,
      actorType: 'platform_admin',
      actorId: actor.id,
      action: 'invoice.created',
      entityType: 'invoice',
      entityId: id,
      metadata: { period_start: start, period_end: end, total_cny: subtotal + tax },
    });
    db.exec('COMMIT');
  } catch (error) {
    db.exec('ROLLBACK');
    throw error;
  }
  return invoiceDetail(db, id);
}

export function invoiceDetail(db, invoiceId) {
  const invoice = db.prepare('SELECT * FROM invoices WHERE id = ?').get(invoiceId);
  if (!invoice) throw new BillingError(404, 'INVOICE_NOT_FOUND', '账单不存在。');
  return {
    ...invoice,
    lines: db.prepare('SELECT * FROM invoice_lines WHERE invoice_id = ? ORDER BY rowid ASC').all(invoiceId),
  };
}

export function listInvoices(db, actor, tenantId = null) {
  if (!actor.is_platform_admin) throw new BillingError(403, 'FORBIDDEN', '仅平台管理员可以查看账单。');
  const rows = tenantId
    ? db.prepare('SELECT * FROM invoices WHERE tenant_id = ? ORDER BY issued_at DESC').all(tenantId)
    : db.prepare('SELECT * FROM invoices ORDER BY issued_at DESC').all();
  return rows.map((row) => invoiceDetail(db, row.id));
}

export function markInvoicePaid(db, actor, invoiceId, { payment_ref = null } = {}) {
  if (!actor.is_platform_admin) throw new BillingError(403, 'FORBIDDEN', '仅平台管理员可以标记收款。');
  const invoice = db.prepare('SELECT * FROM invoices WHERE id = ?').get(invoiceId);
  if (!invoice) throw new BillingError(404, 'INVOICE_NOT_FOUND', '账单不存在。');
  if (invoice.status !== 'open') throw new BillingError(409, 'INVALID_STATE', '只有未结账单可以标记收款。');
  const timestamp = nowIsoString();
  db.prepare("UPDATE invoices SET status = 'paid', paid_at = ?, payment_ref = ? WHERE id = ?").run(
    timestamp,
    payment_ref ? String(payment_ref).slice(0, 200) : null,
    invoiceId,
  );
  auditLog(db, {
    tenantId: invoice.tenant_id,
    actorType: 'platform_admin',
    actorId: actor.id,
    action: 'invoice.paid',
    entityType: 'invoice',
    entityId: invoiceId,
    metadata: { payment_ref },
  });
  return invoiceDetail(db, invoiceId);
}

export function billingSummary(db, user) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new BillingError(403, 'FORBIDDEN', '当前角色不能查看账单。');
  }
  const { start, end } = currentCycle();
  const { subscription, lines, usedHours } = invoiceLinesForTenant(db, user.tenant_id, start, end);
  const total = lines.reduce((sum, line) => sum + Number(line.amount_cny || 0), 0);
  const tax = Number((total * 0.06).toFixed(2));
  return {
    period_start: start,
    period_end: end,
    plan: subscription?.plan_name || null,
    used_ai_hours: usedHours,
    lines,
    subtotal_cny: total,
    tax_cny: tax,
    total_cny: Number((total + tax).toFixed(2)),
    invoices: db.prepare('SELECT * FROM invoices WHERE tenant_id = ? ORDER BY issued_at DESC LIMIT 12').all(user.tenant_id),
  };
}

export function platformRevenue(db, actor) {
  if (!actor.is_platform_admin) throw new BillingError(403, 'FORBIDDEN', '仅平台管理员可以查看收入。');
  const invoices = db.prepare('SELECT * FROM invoices').all();
  const paid = invoices.filter((invoice) => invoice.status === 'paid');
  const open = invoices.filter((invoice) => invoice.status === 'open');
  return {
    invoiced_cny: Number(invoices.reduce((sum, invoice) => sum + invoice.total_cny, 0).toFixed(2)),
    paid_cny: Number(paid.reduce((sum, invoice) => sum + invoice.total_cny, 0).toFixed(2)),
    open_cny: Number(open.reduce((sum, invoice) => sum + invoice.total_cny, 0).toFixed(2)),
    invoice_count: invoices.length,
    open_count: open.length,
  };
}

export { recordUsage };
