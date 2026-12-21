import { newId } from './db.js';

const nowIso = () => new Date().toISOString();

export function recordUsage(
  db,
  {
    tenantId,
    metric,
    quantity,
    unit,
    source,
    refType = null,
    refId = null,
    idempotencyKey,
    billable = 1,
    provider = null,
    providerCostUsd = null,
    metadata = {},
    occurredAt = nowIso(),
  },
) {
  if (!tenantId || !metric || !Number.isFinite(Number(quantity))) {
    const error = new Error('用量事件参数不完整。');
    error.status = 400;
    error.code = 'VALIDATION';
    throw error;
  }
  if (!idempotencyKey) {
    const error = new Error('用量事件缺少幂等键。');
    error.status = 400;
    error.code = 'VALIDATION';
    throw error;
  }
  const existing = db.prepare('SELECT id FROM usage_events WHERE idempotency_key = ?').get(idempotencyKey);
  if (existing) return { id: existing.id, duplicate: true };
  const id = newId('usg');
  db.prepare(
    `INSERT INTO usage_events
      (id, tenant_id, metric, quantity, unit, source, ref_type, ref_id, idempotency_key, billable, provider, provider_cost_usd, metadata_json, occurred_at)
     VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
  ).run(
    id,
    tenantId,
    metric,
    Number(quantity),
    unit || 'count',
    source || 'system',
    refType,
    refId,
    String(idempotencyKey).slice(0, 300),
    billable ? 1 : 0,
    provider,
    providerCostUsd,
    JSON.stringify(metadata || {}),
    occurredAt,
  );
  return { id, duplicate: false };
}

export function recordAiHours(db, { tenantId, sessionId, minutes, transcriptId, provider, billable = true }) {
  const raw = Math.max(0, Number(minutes) || 0) / 60;
  const rounded = Math.ceil(raw * 10) / 10;
  if (rounded <= 0) return null;
  return recordUsage(db, {
    tenantId,
    metric: 'ai_hours',
    quantity: rounded,
    unit: 'hour',
    source: 'transcription',
    refType: 'session',
    refId: sessionId,
    idempotencyKey: `ai_hours:${transcriptId || sessionId}`,
    billable: billable ? 1 : 0,
    provider,
    metadata: { audio_minutes: Number(minutes) || 0, transcript_id: transcriptId || null },
  });
}
