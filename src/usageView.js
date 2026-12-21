import { auditLog, nowIsoString } from './services.js';
import { recordUsage } from './usageStore.js';

export class UsageError extends Error {
  constructor(status, code, message) {
    super(message);
    this.name = 'UsageError';
    this.status = status;
    this.code = code;
  }
}

function parseJson(value, fallback) {
  try {
    return value ? JSON.parse(value) : fallback;
  } catch {
    return fallback;
  }
}

export function listPlans(db) {
  return db
    .prepare('SELECT * FROM plans ORDER BY price_cny ASC, name ASC')
    .all()
    .map((plan) => ({
      ...plan,
      features: parseJson(plan.features_json, []),
      active_jobs: plan.active_jobs,
      channels: plan.channels,
    }));
}

export function tenantSubscription(db, tenantId) {
  const row = db
    .prepare(
      `SELECT s.*, p.code AS plan_code, p.name AS plan_name, p.price_cny, p.features_json,
              p.active_jobs AS plan_active_jobs, p.channels AS plan_channels, p.seats AS plan_seats, p.ai_hours AS plan_ai_hours
       FROM subscriptions s JOIN plans p ON p.id = s.plan_id WHERE s.tenant_id = ?`,
    )
    .get(tenantId);
  return row ? { ...row, features: parseJson(row.features_json, []) } : null;
}

function recentUsageByDay(db, tenantId) {
  return db
    .prepare(
      `SELECT substr(occurred_at, 1, 10) AS day, COALESCE(SUM(quantity),0) AS ai_hours
       FROM usage_events WHERE tenant_id = ? AND metric = 'ai_hours' AND billable = 1
       GROUP BY substr(occurred_at, 1, 10) ORDER BY day DESC LIMIT 14`,
    )
    .all(tenantId)
    .reverse();
}

export function subscriptionUsage(db, tenantId) {
  const subscription = tenantSubscription(db, tenantId);
  const totalAi = db
    .prepare(
      "SELECT COALESCE(SUM(quantity),0) AS total FROM usage_events WHERE tenant_id = ? AND metric = 'ai_hours' AND billable = 1",
    )
    .get(tenantId).total;
  const since = subscription?.period_start || '1970-01-01T00:00:00.000Z';
  const periodAi = db
    .prepare(
      "SELECT COALESCE(SUM(quantity),0) AS total FROM usage_events WHERE tenant_id = ? AND metric = 'ai_hours' AND billable = 1 AND occurred_at >= ?",
    )
    .get(tenantId, since).total;
  const activeSeats = db
    .prepare("SELECT COUNT(*) AS n FROM users WHERE tenant_id = ? AND active = 1 AND role IN ('admin','recruiter','interviewer')")
    .get(tenantId).n;
  const activeJobs = db.prepare("SELECT COUNT(*) AS n FROM jobs WHERE tenant_id = ? AND status = 'recruiting'").get(tenantId).n;
  const last30 = db
    .prepare(
      "SELECT COALESCE(SUM(quantity),0) AS total FROM usage_events WHERE tenant_id = ? AND metric = 'ai_hours' AND billable = 1 AND occurred_at >= ?",
    )
    .get(tenantId, new Date(Date.now() - 30 * 86_400_000).toISOString()).total;
  const quotaHours = subscription?.ai_hours ?? 0;
  const usedHours = Number(periodAi || 0);
  const pct = quotaHours > 0 ? Math.round((usedHours / quotaHours) * 100) : 0;
  return {
    plan: subscription
      ? {
          id: subscription.plan_id,
          code: subscription.plan_code,
          name: subscription.plan_name,
          price_cny: subscription.price_cny,
          features: subscription.features,
          period_start: subscription.period_start,
          period_end: subscription.period_end,
          status: subscription.status,
        }
      : null,
    seats: { used: activeSeats, limit: subscription?.seats ?? null, over: subscription ? activeSeats > subscription.seats : false },
    jobs: { active: activeJobs, limit: subscription?.plan_active_jobs ?? null },
    channels: { limit: subscription?.plan_channels ?? null },
    ai_hours: {
      used: usedHours,
      limit: quotaHours,
      remaining: Math.max(0, quotaHours - usedHours),
      percent: pct,
      last_30d: Number(last30 || 0),
      all_time: Number(totalAi || 0),
      over: quotaHours > 0 && usedHours > quotaHours,
      near_limit: pct >= 80,
    },
    projected_invoice_cny: subscription ? subscription.price_cny : 0,
    usage: recentUsageByDay(db, tenantId),
  };
}

export function tenantUsageForUser(db, user) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new UsageError(403, 'FORBIDDEN', '当前角色不能查看租户用量。');
  }
  return subscriptionUsage(db, user.tenant_id);
}

export function updateSubscription(db, actor, tenantId, input) {
  if (!actor.is_platform_admin) throw new UsageError(403, 'FORBIDDEN', '仅平台管理员可以修改租户订阅。');
  const subscription = tenantSubscription(db, tenantId);
  const changes = [];
  const values = [];
  if (input.plan_id !== undefined) {
    const plan = db.prepare('SELECT * FROM plans WHERE id = ?').get(String(input.plan_id));
    if (!plan) throw new UsageError(400, 'VALIDATION', '套餐不存在。');
    changes.push('plan_id = ?');
    values.push(plan.id);
    if (input.seats === undefined) {
      changes.push('seats = ?');
      values.push(plan.seats);
    }
    if (input.ai_hours === undefined) {
      changes.push('ai_hours = ?');
      values.push(plan.ai_hours);
    }
  }
  if (input.seats !== undefined) {
    const seats = Number(input.seats);
    if (!Number.isInteger(seats) || seats < 1 || seats > 10000) throw new UsageError(400, 'VALIDATION', '席位数不合法。');
    changes.push('seats = ?');
    values.push(seats);
  }
  if (input.ai_hours !== undefined) {
    const aiHours = Number(input.ai_hours);
    if (!Number.isFinite(aiHours) || aiHours < 0 || aiHours > 1_000_000) throw new UsageError(400, 'VALIDATION', 'AI 小时不合法。');
    changes.push('ai_hours = ?');
    values.push(aiHours);
  }
  if (input.status !== undefined) {
    if (!['active', 'trial', 'paused', 'cancelled'].includes(input.status)) {
      throw new UsageError(400, 'VALIDATION', '订阅状态不合法。');
    }
    changes.push('status = ?');
    values.push(input.status);
  }
  if (!changes.length) throw new UsageError(400, 'VALIDATION', '没有可更新的字段。');
  const timestamp = nowIsoString();
  const existing = db.prepare('SELECT * FROM subscriptions WHERE tenant_id = ?').get(tenantId);
  if (existing) {
    db.prepare(`UPDATE subscriptions SET ${changes.join(', ')}, updated_at = ? WHERE tenant_id = ?`).run(
      ...values,
      timestamp,
      tenantId,
    );
  } else {
    const planId = values[0] || 'plan-ai-team';
    const plan = db.prepare('SELECT * FROM plans WHERE id = ?').get(planId);
    db.prepare(
      `INSERT INTO subscriptions (tenant_id, plan_id, seats, ai_hours, period_start, period_end, status, created_at, updated_at)
       VALUES (?,?,?,?,?,?,?,?,?)`,
    ).run(
      tenantId,
      plan.id,
      plan.seats,
      plan.ai_hours,
      new Date().toISOString(),
      new Date(Date.now() + 365 * 86_400_000).toISOString(),
      'active',
      timestamp,
      timestamp,
    );
  }
  auditLog(db, {
    tenantId,
    actorType: 'platform_admin',
    actorId: actor.id,
    action: 'platform.subscription_updated',
    entityType: 'subscription',
    entityId: tenantId,
    metadata: { changes: values },
  });
  return subscriptionUsage(db, tenantId);
}

export function platformOverview(db, actor) {
  if (!actor.is_platform_admin) throw new UsageError(403, 'FORBIDDEN', '仅平台管理员可以查看平台经营数据。');
  const tenants = db.prepare("SELECT * FROM tenants WHERE kind = 'customer' ORDER BY created_at ASC").all();
  const rows = tenants.map((tenant) => {
    const usage = subscriptionUsage(db, tenant.id);
    return {
      id: tenant.id,
      name: tenant.name,
      slug: tenant.slug,
      status: tenant.status,
      created_at: tenant.created_at,
      plan: usage.plan,
      seats: usage.seats,
      ai_hours: usage.ai_hours,
      projected_invoice_cny: usage.projected_invoice_cny,
    };
  });
  const active = rows.filter((row) => row.plan?.status === 'active');
  return {
    generated_at: nowIsoString(),
    tenants: {
      total: rows.length,
      active: active.length,
      trial: rows.filter((row) => row.plan?.status === 'trial').length,
    },
    mrr_proxy_cny: Math.round(active.reduce((sum, row) => sum + (row.plan?.price_cny || 0), 0) / 12),
    arr_proxy_cny: active.reduce((sum, row) => sum + (row.plan?.price_cny || 0), 0),
    ai_hours_used: rows.reduce((sum, row) => sum + (row.ai_hours.used || 0), 0),
    ai_hours_quota: rows.reduce((sum, row) => sum + (row.ai_hours.limit || 0), 0),
    over_quota: rows
      .filter((row) => row.ai_hours.over)
      .map((row) => ({ id: row.id, name: row.name, used: row.ai_hours.used, limit: row.ai_hours.limit })),
    near_quota: rows
      .filter((row) => row.ai_hours.near_limit && !row.ai_hours.over)
      .map((row) => ({ id: row.id, name: row.name, percent: row.ai_hours.percent })),
    rows,
  };
}

export function platformTenantDetail(db, actor, tenantId) {
  if (!actor.is_platform_admin) throw new UsageError(403, 'FORBIDDEN', '仅平台管理员可以查看租户详情。');
  const tenant = db.prepare("SELECT * FROM tenants WHERE id = ? AND kind = 'customer'").get(tenantId);
  if (!tenant) throw new UsageError(404, 'TENANT_NOT_FOUND', '租户不存在。');
  return {
    tenant: { id: tenant.id, name: tenant.name, slug: tenant.slug, status: tenant.status, created_at: tenant.created_at },
    usage: subscriptionUsage(db, tenant.id),
    counts: {
      jobs: db.prepare('SELECT COUNT(*) AS n FROM jobs WHERE tenant_id = ?').get(tenantId).n,
      applications: db.prepare('SELECT COUNT(*) AS n FROM applications WHERE tenant_id = ?').get(tenantId).n,
      sessions: db.prepare('SELECT COUNT(*) AS n FROM sessions WHERE tenant_id = ?').get(tenantId).n,
      users: db.prepare('SELECT COUNT(*) AS n FROM users WHERE tenant_id = ? AND active = 1').get(tenantId).n,
    },
    recent_usage: db
      .prepare(
        'SELECT id, metric, quantity, unit, source, billable, occurred_at FROM usage_events WHERE tenant_id = ? ORDER BY occurred_at DESC LIMIT 30',
      )
      .all(tenantId),
  };
}

export { recordUsage };
