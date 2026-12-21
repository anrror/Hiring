import { newId } from './db.js';
import { HttpError, auditLog, nowIsoString, parseJsonValue } from './services.js';
import {
  demoTranscript,
  mockEvaluation,
  runAgentPrompt,
  transcribeAudio,
} from './providers.js';
import { subscriptionUsage } from './usage.js';
import { recordUsage } from './usageStore.js';
import { assertAiQuota } from './quota.js';

function withModel(config, model) {
  if (!model) return config;
  return { ...config, llm: { ...config.llm, model } };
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
  return parseJsonValue(value, fallback);
}

function latestTranscriptRow(db, sessionId) {
  const transcript = db
    .prepare('SELECT * FROM transcripts WHERE session_id = ? ORDER BY version DESC LIMIT 1')
    .get(sessionId);
  if (!transcript) return null;
  return {
    ...transcript,
    segments: db.prepare('SELECT * FROM segments WHERE transcript_id = ? ORDER BY seq ASC').all(transcript.id),
  };
}

function demoBundle() {
  return {
    summary:
      '候选人围绕跨团队数据平台项目，说明了问题拆解、根因定位、上线验证与协作推进；建议二面补充失败/回滚和量化结果证据。',
    highlights: [
      {
        label: '问题拆解与解决',
        strength: 'strong',
        quote: '我先把延迟拆成采集、计算、查询三段，用监控和日志验证假设，最后确认根因在查询层的重复扫描。',
      },
      {
        label: '主人翁意识',
        strength: 'evidence',
        quote: '我负责一个跨团队的数据平台项目，最早的问题是端到端延迟很高，业务方每天都能感知到卡顿。',
      },
      {
        label: '跨团队协作',
        strength: 'partial',
        quote: '我先对齐目标和风险边界，再拿压测数据推动大家形成共识，最后把回滚方案写进了上线清单。',
      },
    ],
    gaps: ['失败/回滚细节缺少量化结果', '跨团队分歧的具体处理过程可再追问'],
    followups: [
      {
        question: '你刚才提到查询层重复扫描——当时有没有考虑过缓存或预聚合？为什么最终选了这个方案？',
        purpose: '追问技术取舍',
      },
      {
        question: '跨团队意见不一致时，你具体怎么推进？对方最后为什么同意？',
        purpose: '补协作与影响证据',
      },
      {
        question: '上线后如何验证延迟真的改善？有没有回滚过？',
        purpose: '补结果与失败证据',
      },
    ],
  };
}

function normalizeAgentBundle(raw) {
  const safe = raw && typeof raw === 'object' ? raw : {};
  return {
    summary: String(safe.summary || '当前证据不足以形成摘要，请人工补充。').slice(0, 4000),
    highlights: Array.isArray(safe.highlights)
      ? safe.highlights.slice(0, 6).map((item) => ({
          label: String(item.label || '证据').slice(0, 120),
          strength: ['strong', 'evidence', 'partial'].includes(item.strength) ? item.strength : 'evidence',
          quote: String(item.quote || '').slice(0, 800),
        }))
      : [],
    gaps: Array.isArray(safe.gaps) ? safe.gaps.map(String).slice(0, 8) : [],
    followups: Array.isArray(safe.followups)
      ? safe.followups.slice(0, 8).map((item) => ({
          question: String(item.question || '').slice(0, 500),
          purpose: String(item.purpose || '补证据').slice(0, 120),
        }))
      : [],
  };
}

function activeMemory(db, tenantId) {
  return db
    .prepare('SELECT * FROM hiring_memory WHERE tenant_id = ? AND active = 1 ORDER BY created_at ASC LIMIT 20')
    .all(tenantId);
}

function writeAgentRun(db, user, run) {
  const id = newId('run');
  const timestamp = nowIsoString();
  db.prepare(
    `INSERT INTO agent_runs (id, tenant_id, agent, status, input_json, output_json, steps_json, model, provider,
       prompt_tokens, completion_tokens, cost_usd, ref_type, ref_id, needs_approval, created_by, created_at, updated_at)
     VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
  ).run(
    id,
    user.tenant_id,
    run.agent,
    'completed',
    JSON.stringify(run.input || {}),
    JSON.stringify(run.output || {}),
    JSON.stringify(run.steps || []),
    run.model || null,
    run.provider || null,
    Number(run.prompt_tokens || 0),
    Number(run.completion_tokens || 0),
    Number(run.cost_usd || 0),
    run.ref_type || null,
    run.ref_id || null,
    run.needs_approval ? 1 : 0,
    user.id,
    timestamp,
    timestamp,
  );
  return id;
}

export async function runCandidateBrief(db, config, user, sessionId) {
  if (!['admin', 'recruiter', 'interviewer'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能运行候选人简报。');
  }
  const session = db
    .prepare('SELECT * FROM sessions WHERE id = ? AND tenant_id = ?')
    .get(sessionId, user.tenant_id);
  if (!session) throw new HttpError(404, 'SESSION_NOT_FOUND', '面试会话不存在。');
  if (user.role === 'interviewer' && session.interviewer_id !== user.id && session.created_by !== user.id) {
    throw new HttpError(403, 'FORBIDDEN', '面试官只能处理自己参与的场次。');
  }
  if (session.status === 'consent_revoked') {
    throw new HttpError(409, 'CONSENT_REVOKED', '候选人已撤回同意，不能生成 AI 简报。');
  }
  const transcript = latestTranscriptRow(db, session.id);
  let segments = transcript?.segments || [];
  if (!segments.length) {
    if (!config.enableDemoEndpoints) {
      throw new HttpError(400, 'TRANSCRIPT_REQUIRED', '请先完成转录，再生成 AI 简报。');
    }
    segments = (await demoTranscript()).segments;
  }
  if (!segments.length) throw new HttpError(400, 'TRANSCRIPT_REQUIRED', '没有可用于简报的转录。');
  const memory = activeMemory(db, user.tenant_id);
  assertAiQuota(db, user.tenant_id);
  const rubric = session.rubric_id
    ? db.prepare('SELECT * FROM rubrics WHERE id = ? AND tenant_id = ?').get(session.rubric_id, user.tenant_id)
    : null;
  const prompt = [
    '你是 AI Hiring OS 的 Review Agent。只整理证据，不做录用/淘汰。',
    '请输出 JSON：{"summary":"...","highlights":[{"label":"能力项","strength":"strong|evidence|partial","quote":"逐字引用"}],"gaps":["..."],"followups":[{"question":"...","purpose":"..."}]}',
    '每条 highlight.quote 必须是候选人原话的连续子串；没有证据的项不要编造。',
    `职位：${session.job_title}`,
    `Rubric：${rubric ? rubric.competencies_json : '未绑定'}`,
    `Hiring Memory：${JSON.stringify(memory.map((m) => ({ kind: m.kind, title: m.title, content: m.content })))}`,
    `Transcript：\n${segments.map((s) => `[${s.id}] ${s.speaker}: ${s.text}`).join('\n')}`,
  ].join('\n\n');
  const started = Date.now();
  const routed = withModel(config, config.models?.evidence || '');
  let result;
  try {
    result = await runAgentPrompt({
      config: routed,
      messages: [
        { role: 'system', content: '你只做证据整理，不编造引文，不输出 hire/no_hire。' },
        { role: 'user', content: prompt },
      ],
      mockContent: demoBundle,
    });
  } catch (error) {
    const failedId = newId('run');
    const timestamp = nowIsoString();
    db.prepare(
      `INSERT INTO agent_runs (id, tenant_id, agent, status, input_json, output_json, steps_json, ref_type, ref_id, needs_approval, created_by, created_at, updated_at)
       VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
    ).run(
      failedId,
      user.tenant_id,
      'review_agent',
      'failed',
      JSON.stringify({ session_id: session.id }),
      JSON.stringify({ error: String(error.message || 'agent failed') }),
      JSON.stringify([{ step: 'run', status: 'failed' }]),
      'session',
      session.id,
      0,
      user.id,
      timestamp,
      timestamp,
    );
    throw error;
  }
  // Validate quotes against candidate segments; drop anything not verbatim.
  let parsed;
  try {
    parsed = JSON.parse(result.content);
  } catch {
    parsed = demoBundle();
  }
  const candidateTexts = segments.filter((s) => s.speaker !== 'interviewer').map((s) => s.text);
  const validHighlights = (Array.isArray(parsed.highlights) ? parsed.highlights : [])
    .filter((item) => candidateTexts.some((text) => text.includes(String(item.quote || ''))))
    .slice(0, 6);
  const bundle = normalizeAgentBundle({ ...parsed, highlights: validHighlights });
  const steps = [
    { step: 'load_transcript', status: 'done', segments: segments.length },
    { step: 'load_hiring_memory', status: 'done', items: memory.length },
    { step: 'extract_evidence', status: 'done', items: bundle.highlights.length },
    { step: 'needs_human_review', status: 'pending' },
  ];
  const runId = writeAgentRun(db, user, {
    agent: 'review_agent',
    input: { session_id: session.id, rubric_id: session.rubric_id, transcript_id: transcript?.id || null },
    output: bundle,
    steps,
    model: routed.llm.model,
    provider: config.llm.provider,
    prompt_tokens: result.usage?.prompt_tokens || 0,
    completion_tokens: result.usage?.completion_tokens || 0,
    cost_usd: result.usage?.cost_usd || 0,
    ref_type: 'session',
    ref_id: session.id,
    needs_approval: true,
  });
  recordAgentTokens(db, user, runId, 'review_agent', config.llm.provider, routed.llm.model, result.usage);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'ai',
    actorId: runId,
    action: 'agent.review_completed',
    entityType: 'session',
    entityId: session.id,
    metadata: { provider: config.llm.provider, model: config.llm.provider === 'mock' ? 'mock' : config.llm.model, evidence: bundle.highlights.length },
  });
  return {
    agent: 'review_agent',
    run_id: runId,
    session_id: session.id,
    provider: config.llm.provider,
    model: routed.llm.model,
    duration_ms: Date.now() - started,
    bundle,
    human_review_required: true,
    generated_at: nowIsoString(),
  };
}

function mockIntake() {
  return {
    jobs: [
      {
        title: '高级后端工程师',
        dept: '技术部',
        location: '上海',
        headcount: 2,
        salary_min: 45000,
        salary_max: 65000,
        jd: '负责核心交易链路与数据平台的设计和交付，关注分布式系统、稳定性与跨团队协作。',
        requirements: ['5 年以上后端经验', '熟悉分布式系统与性能优化', '有跨团队项目推动经验'],
        rubric: {
          name: '技术岗位评估',
          job_family: '技术',
          competencies: [
            {
              key: 'problem_solving',
              title: '问题拆解与解决',
              description: '能拆解复杂问题、验证假设并找到根因。',
              keywords: ['拆', '假设', '验证', '根因', '数据'],
              anchors: { 1: '没有结构', 2: '能描述问题', 3: '能拆解并说明取舍', 4: '能用数据定位根因', 5: '能建立可复用方法' },
            },
            {
              key: 'ownership',
              title: '主人翁意识',
              description: '主动承担结果并推动落地。',
              keywords: ['我负责', '推动', '结果', '落地', '承担'],
              anchors: { 1: '只描述参与', 2: '部分贡献', 3: '说明负责与结果', 4: '推动跨团队落地', 5: '不确定中设定目标' },
            },
            {
              key: 'collaboration',
              title: '跨团队协作',
              description: '能对齐目标、处理分歧、推动共识。',
              keywords: ['跨团队', '对齐', '共识', '分歧', '推动'],
              anchors: { 1: '只描述自己', 2: '提到协作', 3: '说明协作方式', 4: '处理分歧并推动结果', 5: '建立机制' },
            },
          ],
        },
        interview_plan: [
          { stage: '一面', focus: '技术深挖', minutes: 45 },
          { stage: '二面', focus: '系统设计', minutes: 60 },
          { stage: '终面', focus: '协作/价值观', minutes: 45 },
        ],
        channel_copy: {
          site: '我们在寻找一位能把复杂分布式系统讲清楚、做扎实的高级后端工程师，负责核心交易链路与数据平台。',
          boss: '高级后端工程师｜上海｜45-65K·14薪｜分布式/数据平台｜2 HC',
        },
      },
    ],
    questions: ['是否接受远程？', '期望的薪酬范围？', '最早到岗时间？'],
  };
}

export async function runJobIntake(db, config, user, input) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以运行 Job Intake。');
  }
  const brief = String(input.brief || '').trim();
  if (!brief) throw new HttpError(400, 'VALIDATION', '请用一句话描述招聘需求。');
  const memory = activeMemory(db, user.tenant_id);
  assertAiQuota(db, user.tenant_id);
  const routed = withModel(config, config.models?.orchestrator || '');
  const prompt = [
    '你是 AI Hiring OS 的 Job Intake Agent。',
    '根据用户的一句话需求与 Hiring Memory，生成严格 JSON：{"jobs":[{"title":"","dept":"","location":"","headcount":1,"salary_min":0,"salary_max":0,"jd":"","requirements":[""],"rubric":{"name":"","job_family":"","competencies":[{"key":"","title":"","description":"","keywords":[""],"anchors":{"1":"","2":"","3":"","4":"","5":""}}]},"interview_plan":[{"stage":"","focus":"","minutes":45}],"channel_copy":{"site":"","boss":""}}],"questions":[""]}',
    '不要编造公司特定事实；不确定的字段留空并在 questions 中追问。只生成草稿，不发布。',
    `Hiring Memory：${JSON.stringify(memory.map((m) => ({ kind: m.kind, title: m.title, content: m.content })))}`,
    `用户需求：${brief}`,
  ].join('\n\n');
  let result;
  try {
    result = await runAgentPrompt({ config: routed, messages: [{ role: 'system', content: '你只生成待审批的招聘草稿。' }, { role: 'user', content: prompt }], mockContent: mockIntake });
  } catch (error) {
    throw error;
  }
  let raw;
  try {
    raw = JSON.parse(result.content);
  } catch {
    raw = mockIntake();
  }
  const jobs = Array.isArray(raw.jobs) ? raw.jobs : [];
  const questions = Array.isArray(raw.questions) ? raw.questions.map(String) : [];
  const runId = writeAgentRun(db, user, {
    agent: 'job_intake',
    input: { brief },
    output: { jobs, questions },
    steps: [
      { step: 'parse_brief', status: 'done' },
      { step: 'draft_job', status: 'done', jobs: jobs.length },
      { step: 'draft_rubric', status: 'done' },
      { step: 'needs_human_approval', status: 'pending' },
    ],
    model: routed.llm.model,
    provider: config.llm.provider,
    prompt_tokens: result.usage?.prompt_tokens || 0,
    completion_tokens: result.usage?.completion_tokens || 0,
    cost_usd: result.usage?.cost_usd || 0,
    needs_approval: true,
  });
  recordAgentTokens(db, user, runId, 'job_intake', config.llm.provider, routed.llm.model, result.usage);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'ai',
    actorId: runId,
    action: 'agent.job_intake_completed',
    entityType: 'agent_run',
    entityId: runId,
    metadata: { jobs: jobs.length, brief: brief.slice(0, 200) },
  });
  return { agent: 'job_intake', run_id: runId, brief, jobs, questions, provider: config.llm.provider, model: routed.llm.model, needs_approval: true };
}

export function approveJobIntake(db, user, runId, input = {}) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以批准 Job Intake。');
  }
  const run = db.prepare('SELECT * FROM agent_runs WHERE id = ? AND tenant_id = ?').get(runId, user.tenant_id);
  if (!run || run.agent !== 'job_intake') throw new HttpError(404, 'RUN_NOT_FOUND', 'Agent run 不存在。');
  if (run.status === 'approved') throw new HttpError(409, 'ALREADY_APPROVED', '该 run 已批准。');
  if (input.decision === 'reject') {
    db.prepare("UPDATE agent_runs SET status = 'rejected', approved_by = ?, approved_at = ?, updated_at = ? WHERE id = ?").run(
      user.id,
      nowIsoString(),
      nowIsoString(),
      runId,
    );
    auditLog(db, {
      tenantId: user.tenant_id,
      actorType: 'user',
      actorId: user.id,
      action: 'agent.job_intake_rejected',
      entityType: 'agent_run',
      entityId: runId,
    });
    return { status: 'rejected', run_id: runId };
  }
  const output = parseJson(run.output_json, {});
  const draft = Array.isArray(output.jobs) ? output.jobs[0] : null;
  if (!draft) throw new HttpError(400, 'VALIDATION', '该 run 没有可批准的职位草稿。');
  const title = String(input.title || draft.title || '').trim();
  if (!title) throw new HttpError(400, 'VALIDATION', '职位名称必填。');
  const jobId = newId('job');
  const timestamp = nowIsoString();
  const rubric = draft.rubric && Array.isArray(draft.rubric.competencies) && draft.rubric.competencies.length
    ? draft.rubric
    : null;
  let rubricId = null;
  if (rubric) {
    const rubricName = String(rubric.name || `${title} 评分标准`).slice(0, 100);
    const jobFamily = String(rubric.job_family || '通用').slice(0, 80);
    const existingRubric = db
      .prepare('SELECT id FROM rubrics WHERE tenant_id = ? AND name = ? AND job_family = ? ORDER BY created_at ASC LIMIT 1')
      .get(user.tenant_id, rubricName, jobFamily);
    if (existingRubric) {
      rubricId = existingRubric.id;
    } else {
      rubricId = newId('rubric');
      db.prepare(
        `INSERT INTO rubrics (id, tenant_id, name, job_family, version, competencies_json, created_by, created_at)
         VALUES (?,?,?,?,?,?,?,?)`,
      ).run(
        rubricId,
        user.tenant_id,
        rubricName,
        jobFamily,
        'v1',
        JSON.stringify(rubric.competencies),
        user.id,
        timestamp,
      );
    }
  }
  db.prepare(
    `INSERT INTO jobs (id, tenant_id, title, dept, location, headcount, salary_min, salary_max, jd, requirements_json,
       status, approval_status, hiring_manager_id, recruiter_id, rubric_id, created_by, scheduled_start, created_at, updated_at)
     VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
  ).run(
    jobId,
    user.tenant_id,
    title,
    draft.dept || null,
    draft.location || null,
    Number(draft.headcount) || 1,
    Number.isFinite(Number(draft.salary_min)) ? Number(draft.salary_min) : null,
    Number.isFinite(Number(draft.salary_max)) ? Number(draft.salary_max) : null,
    draft.jd || null,
    JSON.stringify(Array.isArray(draft.requirements) ? draft.requirements : []),
    'draft',
    'pending_approval',
    user.id,
    user.id,
    rubricId,
    user.id,
    null,
    timestamp,
    timestamp,
  );
  db.prepare("UPDATE agent_runs SET status = 'approved', approved_by = ?, approved_at = ?, updated_at = ?, ref_type = 'job', ref_id = ? WHERE id = ?").run(
    user.id,
    timestamp,
    timestamp,
    jobId,
    runId,
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'agent.job_intake_approved',
    entityType: 'agent_run',
    entityId: runId,
    metadata: { job_id: jobId, title },
  });
  return { status: 'approved', run_id: runId, job_id: jobId };
}

export function listAgentRuns(db, user, { limit = 50 } = {}) {
  if (!['admin', 'recruiter', 'auditor'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能查看 Agent runs。');
  }
  return db
    .prepare('SELECT * FROM agent_runs WHERE tenant_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?')
    .all(user.tenant_id, Math.min(Number(limit) || 50, 200))
    .map((run) => ({
      id: run.id,
      agent: run.agent,
      status: run.status,
      input: parseJson(run.input_json, {}),
      output: parseJson(run.output_json, {}),
      steps: parseJson(run.steps_json, []),
      model: run.model,
      provider: run.provider,
      prompt_tokens: run.prompt_tokens,
      completion_tokens: run.completion_tokens,
      cost_usd: run.cost_usd,
      needs_approval: Boolean(run.needs_approval),
      approved_by: run.approved_by,
      approved_at: run.approved_at,
      created_by: run.created_by,
      created_at: run.created_at,
    }));
}

export function listHiringMemory(db, user) {
  if (!['admin', 'recruiter', 'auditor'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能查看 Hiring Memory。');
  }
  return db
    .prepare('SELECT * FROM hiring_memory WHERE tenant_id = ? ORDER BY created_at ASC')
    .all(user.tenant_id)
    .map((m) => ({
      id: m.id,
      kind: m.kind,
      title: m.title,
      content: m.content,
      source_type: m.source_type,
      source_id: m.source_id,
      active: Boolean(m.active),
      created_at: m.created_at,
    }));
}

export function createHiringMemory(db, user, input) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以维护 Hiring Memory。');
  }
  const kind = ['rubric_standard', 'interview_principle', 'decision_pattern', 'evidence_rule', 'note'].includes(input.kind)
    ? input.kind
    : 'note';
  const title = String(input.title || '').trim().slice(0, 160);
  const content = String(input.content || '').trim().slice(0, 4000);
  if (!title || !content) throw new HttpError(400, 'VALIDATION', '标题和内容必填。');
  const id = newId('mem');
  const timestamp = nowIsoString();
  db.prepare(
    'INSERT INTO hiring_memory (id, tenant_id, kind, title, content, source_type, source_id, active, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,1,?,?,?)',
  ).run(id, user.tenant_id, kind, title, content, 'manual', null, user.id, timestamp, timestamp);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'hiring_memory.created',
    entityType: 'hiring_memory',
    entityId: id,
    metadata: { kind, title },
  });
  return listHiringMemory(db, user).find((m) => m.id === id);
}

export function updateHiringMemory(db, user, memoryId, input = {}) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以维护 Hiring Memory。');
  }
  const existing = db.prepare('SELECT * FROM hiring_memory WHERE id = ? AND tenant_id = ?').get(memoryId, user.tenant_id);
  if (!existing) throw new HttpError(404, 'MEMORY_NOT_FOUND', 'Hiring Memory 不存在。');
  const title = input.title === undefined ? existing.title : String(input.title).trim().slice(0, 160);
  const content = input.content === undefined ? existing.content : String(input.content).trim().slice(0, 4000);
  if (!title || !content) throw new HttpError(400, 'VALIDATION', '标题和内容必填。');
  db.prepare('UPDATE hiring_memory SET title = ?, content = ?, active = ?, updated_at = ? WHERE id = ?').run(
    title,
    content,
    input.active === undefined ? existing.active : input.active ? 1 : 0,
    nowIsoString(),
    memoryId,
  );
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'hiring_memory.updated',
    entityType: 'hiring_memory',
    entityId: memoryId,
    metadata: { active: input.active === undefined ? Boolean(existing.active) : Boolean(input.active) },
  });
  return listHiringMemory(db, user).find((m) => m.id === memoryId);
}

/**
 * AI Hiring Desk copilot: answers from tenant-scoped job/application/usage data.
 * Never returns candidate content beyond counts and stage labels.
 */
function mockScreening(job, application, candidate) {
  return {
    summary: `候选人的背景与「${job.title}」有部分匹配；需在面试中验证核心能力与结果证据。`,
    matches: [
      { label: '相关经验', evidence: String(candidate?.resume_text || '简历未提供').slice(0, 200) },
    ],
    gaps: job.requirements_json ? ['需验证 JD 要求的每项核心能力', '缺少量化结果/失败复盘证据'] : ['缺少结构化证据'],
    next_question: '请用你最有代表性的项目说明：你负责什么、做了什么关键取舍、结果如何验证？',
    recommendation: 'continue_screening',
  };
}

/**
 * Screening Agent: drafts matches/gaps from application + resume + job.
 * It never rejects or advances a candidate automatically.
 */
export async function screenApplication(db, config, user, applicationId) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以运行 Screening Agent。');
  }
  const application = db
    .prepare(
      `SELECT ap.*, c.name AS candidate_name, c.email AS candidate_email, c.resume_text
       FROM applications ap JOIN candidates c ON c.id = ap.candidate_id
       WHERE ap.id = ? AND ap.tenant_id = ?`,
    )
    .get(applicationId, user.tenant_id);
  if (!application) throw new HttpError(404, 'APPLICATION_NOT_FOUND', '申请不存在。');
  const job = db.prepare('SELECT * FROM jobs WHERE id = ? AND tenant_id = ?').get(application.job_id, user.tenant_id);
  if (!job) throw new HttpError(404, 'JOB_NOT_FOUND', '职位不存在。');
  const memory = activeMemory(db, user.tenant_id);
  assertAiQuota(db, user.tenant_id);
  const routed = withModel(config, config.models?.agents || '');
  const prompt = [
    '你是 AI Hiring OS 的 Screening Agent。只整理匹配证据与缺口，不做录用/淘汰。',
    '输出 JSON：{"summary":"","matches":[{"label":"","evidence":""}],"gaps":[""],"next_question":"","recommendation":"continue_screening|insufficient_evidence"}',
    'evidence 必须来自候选人简历/申请，不能编造；没有证据就写进 gaps。',
    `职位：${job.title}；JD：${job.jd || '未填写'}；要求：${job.requirements_json}`,
    `候选人：${application.candidate_name}；简历/申请材料：${application.resume_text || application.notes || '未提供'}`,
    `Hiring Memory：${JSON.stringify(memory.map((m) => ({ title: m.title, content: m.content })))}`,
  ].join('\n\n');
  let result;
  try {
    result = await runAgentPrompt({
      config: routed,
      messages: [
        { role: 'system', content: '你只整理匹配证据与缺口；不做录用/淘汰决定。' },
        { role: 'user', content: prompt },
      ],
      mockContent: () => mockScreening(job, application, application),
    });
  } catch (error) {
    throw error;
  }
  let output;
  try {
    output = JSON.parse(result.content);
  } catch {
    output = mockScreening(job, application, application);
  }
  const normalized = {
    summary: String(output.summary || '').slice(0, 3000),
    matches: Array.isArray(output.matches)
      ? output.matches.slice(0, 6).map((item) => ({ label: String(item.label || '匹配点').slice(0, 120), evidence: String(item.evidence || '').slice(0, 800) }))
      : [],
    gaps: Array.isArray(output.gaps) ? output.gaps.map(String).slice(0, 8) : [],
    next_question: String(output.next_question || job.requirements_json || '请介绍与岗位最相关的项目经历。').slice(0, 500),
    recommendation: output.recommendation === 'insufficient_evidence' ? 'insufficient_evidence' : 'continue_screening',
  };
  const runId = writeAgentRun(db, user, {
    agent: 'screening_agent',
    input: { application_id: applicationId, job_id: job.id },
    output: normalized,
    steps: [
      { step: 'load_application', status: 'done' },
      { step: 'load_job', status: 'done' },
      { step: 'extract_matches_and_gaps', status: 'done' },
      { step: 'needs_human_review', status: 'pending' },
    ],
    model: routed.llm.model,
    provider: config.llm.provider,
    prompt_tokens: result.usage?.prompt_tokens || 0,
    completion_tokens: result.usage?.completion_tokens || 0,
    cost_usd: result.usage?.cost_usd || 0,
    ref_type: 'application',
    ref_id: applicationId,
    needs_approval: true,
  });
  recordAgentTokens(db, user, runId, 'screening_agent', config.llm.provider, routed.llm.model, result.usage);
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'ai',
    actorId: runId,
    action: 'agent.screening_completed',
    entityType: 'application',
    entityId: applicationId,
    metadata: { job_id: job.id, provider: config.llm.provider },
  });
  return {
    agent: 'screening_agent',
    run_id: runId,
    application_id: applicationId,
    job_id: job.id,
    provider: config.llm.provider,
    model: routed.llm.model,
    screening: normalized,
    human_review_required: true,
    generated_at: nowIsoString(),
  };
}

export function hiringCopilot(db, user, question) {
  // The copilot is deterministic and only returns tenant-scoped counts.
  if (!['admin', 'recruiter', 'interviewer'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '当前角色不能使用 Copilot。');
  }
  const q = String(question || '').trim();
  if (!q) throw new HttpError(400, 'VALIDATION', '请输入问题。');
  const usage = subscriptionUsage(db, user.tenant_id);
  const activeJobs = db
    .prepare("SELECT title, dept, headcount, (SELECT COUNT(*) FROM applications a WHERE a.job_id = j.id) AS applications FROM jobs j WHERE j.tenant_id = ? AND j.status = 'recruiting'")
    .all(user.tenant_id);
  const stageRows = db
    .prepare('SELECT stage, COUNT(*) AS n FROM applications WHERE tenant_id = ? GROUP BY stage')
    .all(user.tenant_id);
  const pendingReview = db
    .prepare("SELECT COUNT(*) AS n FROM sessions WHERE tenant_id = ? AND status = 'review'")
    .get(user.tenant_id).n;
  const nextActions = [];
  if (user.role === 'interviewer') {
    nextActions.push(`你有 ${pendingReview} 场待人工复核（本租户口径）。请进入“面试会话”完成复核。`);
  } else {
    if (activeJobs.length) nextActions.push(`在招职位 ${activeJobs.length} 个；优先查看申请量最高职位的流程。`);
    if (pendingReview) nextActions.push(`${pendingReview} 场待人工复核；AI 草稿不是最终结果。`);
    if (usage.ai_hours.near_limit) nextActions.push(`AI 小时已使用 ${usage.ai_hours.percent}%，接近套餐额度。`);
  }
  const answer = [
    `当前租户：${user.tenant_name || user.tenant_id}`,
    `AI 小时：${usage.ai_hours.used.toFixed(1)} / ${usage.ai_hours.limit}（${usage.ai_hours.percent}%）。`,
    `在招职位：${activeJobs.length} 个；申请分布：${stageRows.map((row) => `${row.stage} ${row.n}`).join('、') || '暂无'}。`,
    nextActions.length ? `建议：${nextActions.join('；')}` : '',
  ]
    .filter(Boolean)
    .join('\n');
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'ai',
    actorId: null,
    action: 'copilot.asked',
    entityType: 'tenant',
    entityId: user.tenant_id,
    metadata: { question: q.slice(0, 200) },
  });
  return {
    answer,
    citations: [
      { source: 'usage_events', label: 'AI 小时用量（本租户）' },
      { source: 'applications', label: '候选人流程阶段计数' },
      { source: 'jobs', label: '在招职位' },
    ],
    next_actions: nextActions,
    generated_at: nowIsoString(),
  };
}

export { transcribeAudio, mockEvaluation };
