import { newId } from './db.js';
import { HttpError, auditLog, nowIsoString } from './services.js';
import { recordUsage } from './usageStore.js';
import { runAgentPrompt } from './providers.js';
import { assertAiQuota } from './quota.js';

function withModel(config, model) {
  return model ? { ...config, llm: { ...config.llm, model } } : config;
}

function recordAgentTokens(db, user, runId, agent, provider, model, usage) {
  const total = Number(usage?.prompt_tokens || 0) + Number(usage?.completion_tokens || 0);
  if (!total) return;
  recordUsage(db, {
    tenantId: user.tenant_id,
    metric: 'llm_tokens',
    quantity: total,
    unit: 'token',
    source: `agent:${agent}`,
    refType: 'agent_run',
    refId: runId,
    idempotencyKey: `agent_tokens:${runId}`,
    billable: 0,
    provider: provider || 'mock',
    providerCostUsd: Number(usage?.cost_usd || 0),
    metadata: { prompt_tokens: Number(usage?.prompt_tokens || 0), completion_tokens: Number(usage?.completion_tokens || 0) },
  });
}

function parseJson(value, fallback) {
  try {
    return value ? JSON.parse(value) : fallback;
  } catch {
    return fallback;
  }
}

function canUseSourcing(user) {
  return ['admin', 'recruiter'].includes(user.role);
}

function requireSourcing(user) {
  if (!canUseSourcing(user)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以使用 Sourcing Agent。');
}

export function listTalent(db, user, { q } = {}) {
  requireSourcing(user);
  let rows = db.prepare('SELECT * FROM talent_pool WHERE tenant_id = ? ORDER BY created_at DESC').all(user.tenant_id);
  const needle = String(q || '').trim().toLowerCase();
  if (needle) {
    rows = rows.filter((row) =>
      [row.name, row.email, row.headline, row.location, row.skills_json, row.notes]
        .join(' ')
        .toLowerCase()
        .includes(needle),
    );
  }
  return rows.map((row) => ({
    id: row.id,
    name: row.name,
    email: row.email,
    headline: row.headline,
    skills: parseJson(row.skills_json, []),
    location: row.location,
    source: row.source,
    notes: row.notes,
    created_at: row.created_at,
  }));
}

export function createTalent(db, user, input) {
  requireSourcing(user);
  const name = String(input.name || '').trim().slice(0, 120);
  if (!name) throw new HttpError(400, 'VALIDATION', '候选人姓名必填。');
  const email = input.email ? String(input.email).trim().toLowerCase() : null;
  if (email) {
    const duplicate = db.prepare('SELECT id FROM talent_pool WHERE tenant_id = ? AND lower(email) = lower(?)').get(user.tenant_id, email);
    if (duplicate) throw new HttpError(409, 'TALENT_EXISTS', '该邮箱已在人才库中。');
  }
  const id = newId('talent');
  const timestamp = nowIsoString();
  db.prepare(
    `INSERT INTO talent_pool (id, tenant_id, name, email, headline, skills_json, location, source, notes, created_by, created_at, updated_at)
     VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
  ).run(
    id,
    user.tenant_id,
    name,
    email,
    input.headline ? String(input.headline).slice(0, 200) : null,
    JSON.stringify(Array.isArray(input.skills) ? input.skills.map(String).slice(0, 20) : []),
    input.location ? String(input.location).slice(0, 120) : null,
    input.source ? String(input.source).slice(0, 80) : 'manual',
    input.notes ? String(input.notes).slice(0, 3000) : null,
    user.id,
    timestamp,
    timestamp,
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'talent.created',
    entityType: 'talent',
    entityId: id,
    metadata: { source: input.source || 'manual' },
  });
  return listTalent(db, user).find((row) => row.id === id);
}

function mockSourcing(job, talents) {
  const requirements = parseJson(job.requirements_json, []);
  return {
    summary: `基于职位要求与人才库 ${talents.length} 位候选人，生成以下可人工核验的潜在匹配。`,
    candidates: talents.slice(0, 8).map((talent) => ({
      talent_id: talent.id,
      name: talent.name,
      why: `与「${job.title}」的岗位方向存在相关性；来源：${talent.source || '人才库'}`,
      evidence: [talent.headline || '简历摘要未提供', `技能：${(parseJson(talent.skills_json, []) || []).join('、') || '未填写'}`],
      gaps: ['需要人工确认经历真实性与岗位硬性要求'],
      outreach: `你好，${talent.name}，我们正在招聘${job.title}，看到你在相关方向有经验，方便聊聊吗？`,
    })),
    requirements,
  };
}

/**
 * Sourcing Agent: ranks authorized talent pool entries against a job.
 * It never contacts candidates automatically and never scrapes external sources.
 */
export async function runSourcing(db, config, user, jobId) {
  requireSourcing(user);
  const job = db.prepare('SELECT * FROM jobs WHERE id = ? AND tenant_id = ?').get(String(jobId || ''), user.tenant_id);
  if (!job) throw new HttpError(404, 'JOB_NOT_FOUND', '职位不存在。');
  const talents = db.prepare('SELECT * FROM talent_pool WHERE tenant_id = ? ORDER BY created_at DESC LIMIT 50').all(user.tenant_id);
  assertAiQuota(db, user.tenant_id);
  const prompt = [
    '你是 AI Hiring OS 的 Sourcing Agent。仅基于给定的人才库与职位要求，给出可人工核验的潜在匹配；不得抓取或编造外部候选人。',
    '输出 JSON：{"summary":"","candidates":[{"talent_id":"","name":"","why":"","evidence":[""],"gaps":[""],"outreach":""}]}',
    '没有足够匹配时返回空 candidates，并在 summary 说明来源缺口。',
    `职位：${job.title}；地点：${job.location || ''}；JD：${job.jd || ''}；要求：${job.requirements_json}`,
    `人才库：${JSON.stringify(talents.map((t) => ({ id: t.id, name: t.name, headline: t.headline, skills: parseJson(t.skills_json, []), location: t.location, source: t.source })))}`,
  ].join('\n\n');
  const routed = withModel(config, config.models?.agents || '');
  const result = await runAgentPrompt({
    config: routed,
    messages: [
      { role: 'system', content: '你只基于授权人才库做匹配；不抓取，不联系候选人，不做录用决定。' },
      { role: 'user', content: prompt },
    ],
    mockContent: () => mockSourcing(job, talents),
  });
  let raw;
  try {
    raw = JSON.parse(result.content);
  } catch {
    raw = mockSourcing(job, talents);
  }
  const candidates = Array.isArray(raw.candidates)
    ? raw.candidates.slice(0, 10).map((item) => ({
        talent_id: String(item.talent_id || ''),
        name: String(item.name || ''),
        why: String(item.why || '').slice(0, 1000),
        evidence: Array.isArray(item.evidence) ? item.evidence.map(String).slice(0, 6) : [],
        gaps: Array.isArray(item.gaps) ? item.gaps.map(String).slice(0, 6) : [],
        outreach: String(item.outreach || '').slice(0, 1000),
      }))
    : [];
  const runId = newId('run');
  const timestamp = nowIsoString();
  db.prepare(
    `INSERT INTO agent_runs (id, tenant_id, agent, status, input_json, output_json, steps_json, model, provider, prompt_tokens, completion_tokens, cost_usd, ref_type, ref_id, needs_approval, created_by, created_at, updated_at)
     VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
  ).run(
    runId,
    user.tenant_id,
    'sourcing_agent',
    'completed',
    JSON.stringify({ job_id: job.id, pool_size: talents.length }),
    JSON.stringify({ summary: String(raw.summary || ''), candidates }),
    JSON.stringify([
      { step: 'load_job', status: 'done' },
      { step: 'search_authorized_talent_pool', status: 'done', talents: talents.length },
      { step: 'draft_outreach', status: 'done' },
      { step: 'needs_human_approval', status: 'pending' },
    ]),
    routed.llm.model,
    config.llm.provider,
    result.usage?.prompt_tokens || 0,
    result.usage?.completion_tokens || 0,
    result.usage?.cost_usd || 0,
    'job',
    job.id,
    1,
    user.id,
    timestamp,
    timestamp,
  );
  recordAgentTokens(db, user, runId, 'sourcing_agent', config.llm.provider, routed.llm.model, result.usage);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'ai',
    actorId: runId,
    action: 'agent.sourcing_completed',
    entityType: 'job',
    entityId: job.id,
    metadata: { pool_size: talents.length, candidates: candidates.length },
  });
  return {
    agent: 'sourcing_agent',
    run_id: runId,
    job_id: job.id,
    summary: String(raw.summary || ''),
    candidates,
    source: 'tenant_talent_pool_only',
    provider: config.llm.provider,
    model: routed.llm.model,
    human_approval_required: true,
  };
}
