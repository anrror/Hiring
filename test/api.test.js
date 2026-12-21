import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createApp } from '../src/server.js';
import { runRetention } from '../src/retention.js';
import { DEFAULT_RUBRIC } from '../src/db.js';

let app;
let base;
let tempDir;

function makeClient() {
  let cookie = '';
  async function request(urlPath, { method = 'GET', body, headers = {} } = {}) {
    const h = { ...headers };
    if (cookie) h.cookie = cookie;
    let payload = body;
    const isBinary = Buffer.isBuffer(body) || body instanceof Blob;
    if (body && !isBinary && typeof body !== 'string') {
      payload = JSON.stringify(body);
      if (!h['Content-Type']) h['Content-Type'] = 'application/json';
    }
    const response = await fetch(base + urlPath, { method, headers: h, body: payload });
    const setCookies = response.headers.getSetCookie?.() || [];
    if (setCookies.length) cookie = setCookies[0].split(';')[0];
    const text = await response.text();
    let data;
    try {
      data = text ? JSON.parse(text) : {};
    } catch {
      data = { raw: text };
    }
    return { response, status: response.status, data, text };
  }
  return {
    request,
    async login(email, password = 'DemoPass123!') {
      const result = await request('/api/auth/login', { method: 'POST', body: { email, password } });
      assert.equal(result.status, 200, `login failed for ${email}: ${result.text}`);
      return result;
    },
  };
}

async function loginClient(email, password = 'DemoPass123!') {
  const client = makeClient();
  await client.login(email, password);
  return client;
}

async function createSession(client, overrides = {}) {
  const result = await client.request('/api/sessions', {
    method: 'POST',
    body: {
      candidate_name: '李雷',
      job_title: '高级后端工程师',
      mode: 'video',
      rubric_id: 'rubric-a-general',
      ...overrides,
    },
  });
  assert.equal(result.status, 201, result.text);
  return result.data;
}

function tokenFromLink(link) {
  return new URL(link).pathname.split('/').pop();
}

async function grantAll(session) {
  const publicClient = makeClient();
  const token = tokenFromLink(session.candidate_link);
  const result = await publicClient.request(`/api/public/consent/${token}`, {
    method: 'POST',
    body: { decision: 'grant', scopes: ['record', 'transcribe', 'ai_evaluate'] },
  });
  assert.equal(result.status, 200, result.text);
  return result.data;
}

async function createReadySession(client, overrides = {}) {
  const session = await createSession(client, overrides);
  await grantAll(session);
  return session;
}

function findItem(evaluation, competency) {
  return evaluation.items.find((item) => item.competency === competency);
}

before(async () => {
  tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'interviewos-test-'));
  app = createApp({
    config: {
      DATA_DIR: tempDir,
      PUBLIC_BASE_URL: 'http://test.local',
      ASR_PROVIDER: 'mock',
      LLM_PROVIDER: 'mock',
      ENABLE_DEMO_ENDPOINTS: 'true',
      DEMO_PASSWORD: 'DemoPass123!',
      NODE_ENV: 'test',
    },
  });
  await new Promise((resolve) => app.server.listen(0, '127.0.0.1', resolve));
  base = `http://127.0.0.1:${app.server.address().port}`;
});

after(async () => {
  if (app) await app.close();
  if (tempDir) fs.rmSync(tempDir, { recursive: true, force: true });
});

test('health, login, and unauthenticated access', async () => {
  const anonymous = makeClient();
  const health = await anonymous.request('/api/health');
  assert.equal(health.status, 200);
  assert.equal(health.data.ok, true);
  const session = await anonymous.request('/api/auth/session');
  assert.equal(session.status, 200);
  assert.equal(session.data.user, null);
  const sessions = await anonymous.request('/api/sessions');
  assert.equal(sessions.status, 401);
  const client = await loginClient('recruiter@demo.local');
  const me = await client.request('/api/me');
  assert.equal(me.status, 200);
  assert.equal(me.data.user.role, 'recruiter');
  assert.equal(me.data.user.tenantName, '星河科技');
});

test('creates a session, exposes a public consent link, and grants scopes', async () => {
  const client = await loginClient('recruiter@demo.local');
  const session = await createSession(client, { candidate_name: '韩梅梅', candidate_email: 'han@example.com' });
  assert.equal(session.status, 'awaiting_consent');
  assert.match(session.candidate_link, /^http:\/\/test\.local\/consent\/.+/);
  const token = tokenFromLink(session.candidate_link);
  const publicClient = makeClient();
  const before = await publicClient.request(`/api/public/consent/${token}`);
  assert.equal(before.status, 200);
  assert.equal(before.data.session.status, 'awaiting_consent');
  assert.equal(before.data.consent[0].status, 'not_requested');
  const invalidScope = await publicClient.request(`/api/public/consent/${token}`, {
    method: 'POST',
    body: { decision: 'grant', scopes: ['transcribe'] },
  });
  assert.equal(invalidScope.status, 400);
  assert.match(invalidScope.data.error.message, /录制/);
  const grant = await publicClient.request(`/api/public/consent/${token}`, {
    method: 'POST',
    body: { decision: 'grant', scopes: ['record', 'transcribe', 'ai_evaluate'], method: 'web_link' },
  });
  assert.equal(grant.status, 200, grant.text);
  assert.equal(grant.data.session.status, 'ready');
  assert.equal(grant.data.consent.find((c) => c.scope === 'record').status, 'granted');
  const again = await publicClient.request(`/api/public/consent/${token}`, {
    method: 'POST',
    body: { decision: 'grant', scopes: ['record'] },
  });
  assert.equal(again.status, 409);
  assert.equal(again.data.error.code, 'CONSENT_ALREADY_GRANTED');
  const detail = await client.request(`/api/sessions/${session.id}`);
  assert.equal(detail.status, 200);
  assert.equal(detail.data.status, 'ready');
  assert.ok(detail.data.candidate_link);
});

test('refuses consent, enters manual mode, and completes without AI data', async () => {
  const client = await loginClient('recruiter@demo.local');
  const session = await createSession(client, { candidate_name: '拒绝候选人' });
  const token = tokenFromLink(session.candidate_link);
  const publicClient = makeClient();
  const refused = await publicClient.request(`/api/public/consent/${token}`, {
    method: 'POST',
    body: { decision: 'refuse', scopes: [] },
  });
  assert.equal(refused.status, 200, refused.text);
  assert.equal(refused.data.session.status, 'manual');
  assert.ok(refused.data.consent.every((c) => c.status === 'refused'));
  const blocked = await client.request(`/api/sessions/${session.id}/demo-transcribe`, { method: 'POST', body: {} });
  assert.equal(blocked.status, 403);
  assert.equal(blocked.data.error.code, 'CONSENT_REQUIRED');
  const manual = await client.request(`/api/sessions/${session.id}/manual`, {
    method: 'POST',
    body: { notes: '候选人拒绝录音；已用纸笔完成记录。' },
  });
  assert.equal(manual.status, 200, manual.text);
  assert.equal(manual.data.status, 'completed');
  assert.equal(manual.data.transcript, null);
  assert.equal(manual.data.evaluation, null);
  assert.equal(manual.data.manual_notes, '候选人拒绝录音；已用纸笔完成记录。');
});

test('record-only scope allows upload but blocks transcription and AI evaluation', async () => {
  const client = await loginClient('recruiter@demo.local');
  const session = await createSession(client, { candidate_name: '部分同意候选人' });
  const token = tokenFromLink(session.candidate_link);
  const publicClient = makeClient();
  const grant = await publicClient.request(`/api/public/consent/${token}`, {
    method: 'POST',
    body: { decision: 'grant', scopes: ['record'] },
  });
  assert.equal(grant.status, 200, grant.text);
  const wav = Buffer.from('RIFF' + '0'.repeat(40));
  const upload = await client.request(`/api/sessions/${session.id}/audio?filename=demo.wav`, {
    method: 'POST',
    headers: { 'Content-Type': 'audio/wav' },
    body: wav,
  });
  assert.equal(upload.status, 201, upload.text);
  const transcribe = await client.request(`/api/sessions/${session.id}/transcribe`, { method: 'POST', body: {} });
  assert.equal(transcribe.status, 403);
  assert.equal(transcribe.data.error.code, 'CONSENT_REQUIRED');
  const detail = await client.request(`/api/sessions/${session.id}`);
  assert.equal(detail.data.status, 'processing');
  assert.ok(detail.data.audio);
  assert.equal(detail.data.audio.filename, 'demo.wav');
});

test('full evidence flow: audio upload -> mock ASR -> draft evaluation -> human review -> submit -> export', async () => {
  const client = await loginClient('recruiter@demo.local');
  const session = await createReadySession(client, { candidate_name: '完整流程候选人', rubric_id: 'rubric-a-tech' });
  const wav = Buffer.from('RIFF' + '0'.repeat(80));
  const upload = await client.request(`/api/sessions/${session.id}/audio?filename=interview.wav`, {
    method: 'POST',
    headers: { 'Content-Type': 'audio/wav' },
    body: wav,
  });
  assert.equal(upload.status, 201, upload.text);
  const transcribe = await client.request(`/api/sessions/${session.id}/transcribe`, { method: 'POST', body: {} });
  assert.equal(transcribe.status, 200, transcribe.text);
  assert.equal(transcribe.data.transcript.segments.length, 8);
  assert.equal(transcribe.data.transcript.provider, 'mock:fixture');
  const evaluationResponse = await client.request(`/api/sessions/${session.id}/evaluate`, { method: 'POST', body: {} });
  assert.equal(evaluationResponse.status, 200, evaluationResponse.text);
  const evaluation = evaluationResponse.data.evaluation;
  assert.equal(evaluation.status, 'draft');
  assert.equal(evaluation.human_final, false);
  assert.equal(evaluation.items.length, 4);
  assert.ok(evaluation.items.every((item) => item.evidence.length > 0));
  // Evidence quotes must be exact substrings of a current segment.
  for (const item of evaluation.items) {
    for (const evidence of item.evidence) {
      const segment = evaluationResponse.data.transcript.segments.find((s) => s.id === evidence.segment_id);
      assert.ok(segment, 'evidence segment must exist');
      assert.ok(segment.text.includes(evidence.quote), 'evidence quote must be exact');
      assert.equal(segment.speaker, 'candidate', 'evidence must come from the candidate, not the interviewer');
    }
  }
  const pending = await client.request(`/api/evaluations/${evaluation.id}/submit`, { method: 'POST', body: {} });
  assert.equal(pending.status, 409);
  assert.equal(pending.data.error.code, 'REVIEW_REQUIRED');
  for (const item of evaluation.items) {
    const patch = await client.request(`/api/evaluations/${evaluation.id}/items/${item.id}`, {
      method: 'PATCH',
      body: { human_score: item.score, reviewed: true, human_note: '已核对证据。' },
    });
    assert.equal(patch.status, 200, patch.text);
    assert.equal(patch.data.item.reviewed, true);
  }
  const submitted = await client.request(`/api/evaluations/${evaluation.id}/submit`, { method: 'POST', body: {} });
  assert.equal(submitted.status, 200, submitted.text);
  assert.equal(submitted.data.status, 'submitted');
  assert.equal(submitted.data.human_final, true);
  const exportCsv = await client.request(`/api/sessions/${session.id}/export?format=csv`);
  assert.equal(exportCsv.status, 200);
  assert.match(exportCsv.text, /competency/);
  assert.match(exportCsv.text, /problem_solving|system_design/);
  const exportJson = await client.request(`/api/sessions/${session.id}/export?format=json`);
  assert.equal(exportJson.status, 200);
  assert.equal(exportJson.data.evaluation.status, 'submitted');
  assert.equal(exportJson.data.evaluation.recommendation.startsWith('hire'), false);
  assert.ok(
    app.db.prepare("SELECT id FROM audit_logs WHERE action = 'scorecard.exported' AND entity_id = ?").get(session.id),
    'export must be audited',
  );
});

test('human evidence quote must be locatable', async () => {
  const client = await loginClient('recruiter@demo.local');
  const session = await createReadySession(client, { candidate_name: '证据校验候选人' });
  await client.request(`/api/sessions/${session.id}/demo-transcribe`, { method: 'POST', body: {} });
  const evaluation = (await client.request(`/api/sessions/${session.id}/evaluate`, { method: 'POST', body: {} })).data.evaluation;
  const item = evaluation.items[0];
  const bad = await client.request(`/api/evaluations/${evaluation.id}/items/${item.id}`, {
    method: 'PATCH',
    body: { human_evidence_quote: '这句并不存在于转录中' },
  });
  assert.equal(bad.status, 400);
  assert.equal(bad.data.error.code, 'EVIDENCE_NOT_FOUND');
  const good = await client.request(`/api/evaluations/${evaluation.id}/items/${item.id}`, {
    method: 'PATCH',
    body: { human_evidence_quote: '我先把延迟拆成采集、计算、查询三段', reviewed: true },
  });
  assert.equal(good.status, 200, good.text);
  assert.equal(good.data.item.evidence.length, 1);
});

test('candidate withdrawal removes audio, transcript, and evaluation', async () => {
  const client = await loginClient('recruiter@demo.local');
  const session = await createReadySession(client, { candidate_name: '撤回候选人' });
  await client.request(`/api/sessions/${session.id}/demo-transcribe`, { method: 'POST', body: {} });
  await client.request(`/api/sessions/${session.id}/evaluate`, { method: 'POST', body: {} });
  const token = tokenFromLink(session.candidate_link);
  const publicClient = makeClient();
  const revoked = await publicClient.request(`/api/public/consent/${token}`, {
    method: 'POST',
    body: { decision: 'withdraw', scopes: [] },
  });
  assert.equal(revoked.status, 200, revoked.text);
  assert.equal(revoked.data.session.status, 'consent_revoked');
  assert.ok(revoked.data.consent.every((c) => c.status === 'revoked'));
  const detail = await client.request(`/api/sessions/${session.id}`);
  assert.equal(detail.status, 200);
  assert.equal(detail.data.transcript, null);
  assert.equal(detail.data.evaluation, null);
  assert.equal(detail.data.audio, null);
  assert.equal(detail.data.status, 'consent_revoked');
});

test('tenant isolation and role permissions', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const session = await createReadySession(recruiter, { candidate_name: '隔离候选人' });
  await recruiter.request(`/api/sessions/${session.id}/demo-transcribe`, { method: 'POST', body: {} });
  const otherAdmin = await loginClient('admin@other.local');
  const crossTenant = await otherAdmin.request(`/api/sessions/${session.id}`);
  assert.equal(crossTenant.status, 404);
  const wrongRubric = await otherAdmin.request('/api/sessions', {
    method: 'POST',
    body: { candidate_name: '跨租户', job_title: '测试', mode: 'video', rubric_id: 'rubric-a-general' },
  });
  assert.equal(wrongRubric.status, 400);
  const observer = await loginClient('observer@demo.local');
  const view = await observer.request(`/api/sessions/${session.id}`);
  assert.equal(view.status, 403, 'observer must not see a session unless explicitly invited');
  const grant = await recruiter.request(`/api/sessions/${session.id}/observers`, {
    method: 'POST',
    body: { observer_id: 'u-a-observer' },
  });
  assert.equal(grant.status, 201, grant.text);
  const invitedView = await observer.request(`/api/sessions/${session.id}`);
  assert.equal(invitedView.status, 200);
  const revoke = await recruiter.request(`/api/sessions/${session.id}/observers/u-a-observer`, { method: 'DELETE' });
  assert.equal(revoke.status, 200);
  const revokedView = await observer.request(`/api/sessions/${session.id}`);
  assert.equal(revokedView.status, 403);
  const observerCreate = await observer.request('/api/sessions', {
    method: 'POST',
    body: { candidate_name: '观察员', job_title: '测试', mode: 'video', rubric_id: 'rubric-a-general' },
  });
  assert.equal(observerCreate.status, 403);
  const auditor = await loginClient('auditor@demo.local');
  const auditorView = await auditor.request(`/api/sessions/${session.id}`);
  assert.equal(auditorView.status, 403);
  const auditorAudit = await auditor.request('/api/audit');
  assert.equal(auditorAudit.status, 200);
  const recruiterAudit = await recruiter.request('/api/audit');
  assert.equal(recruiterAudit.status, 403);
});

test('phone mode is out of Evidence Core scope', async () => {
  const client = await loginClient('recruiter@demo.local');
  const phone = await client.request('/api/sessions', {
    method: 'POST',
    body: { candidate_name: '电话候选人', job_title: '测试', mode: 'phone', rubric_id: 'rubric-a-general' },
  });
  assert.equal(phone.status, 400);
  assert.match(phone.data.error.message, /电话桥/);
});

test('rubric creation, validation, versioning and permissions', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const seeded = await recruiter.request('/api/rubrics');
  assert.equal(seeded.status, 200);
  assert.ok(seeded.data.rubrics.some((r) => r.name === '销售/门店评估'));
  const created = await recruiter.request('/api/rubrics', {
    method: 'POST',
    body: {
      name: '客户成功评估',
      job_family: '客户成功',
      competencies: DEFAULT_RUBRIC.competencies,
    },
  });
  assert.equal(created.status, 201, created.text);
  assert.equal(created.data.version, 'v1');
  assert.equal(created.data.competency_count, 4);
  const rubricId = created.data.id;
  const detail = await recruiter.request(`/api/rubrics/${rubricId}`);
  assert.equal(detail.status, 200);
  assert.equal(detail.data.competencies.length, 4);
  assert.ok(detail.data.competencies[0].anchors['5']);

  const duplicate = await recruiter.request('/api/rubrics', {
    method: 'POST',
    body: {
      name: '客户成功评估',
      job_family: '客户成功',
      competencies: DEFAULT_RUBRIC.competencies,
    },
  });
  assert.equal(duplicate.status, 409);
  assert.equal(duplicate.data.error.code, 'RUBRIC_EXISTS');

  const invalid = await recruiter.request('/api/rubrics', {
    method: 'POST',
    body: {
      name: '缺少锚点',
      job_family: '测试',
      competencies: [{ ...DEFAULT_RUBRIC.competencies[0], anchors: { 1: 'only one' } }],
    },
  });
  assert.equal(invalid.status, 400);
  assert.equal(invalid.data.error.code, 'VALIDATION');

  const interviewer = await loginClient('interviewer@demo.local');
  const forbidden = await interviewer.request('/api/rubrics', {
    method: 'POST',
    body: { name: '越权', job_family: '测试', competencies: DEFAULT_RUBRIC.competencies },
  });
  assert.equal(forbidden.status, 403);

  const version = await recruiter.request(`/api/rubrics/${rubricId}/versions`, {
    method: 'POST',
    body: { name: '客户成功评估', job_family: '客户成功', competencies: DEFAULT_RUBRIC.competencies },
  });
  assert.equal(version.status, 201, version.text);
  assert.equal(version.data.version, 'v2');
  assert.notEqual(version.data.id, rubricId);

  const session = await createSession(recruiter, {
    candidate_name: 'Rubric版本候选人',
    rubric_id: rubricId,
  });
  const versioned = await recruiter.request(`/api/rubrics/${rubricId}/versions`, {
    method: 'POST',
    body: { competencies: DEFAULT_RUBRIC.competencies },
  });
  assert.equal(versioned.data.version, 'v3');
  const sessionDetail = await recruiter.request(`/api/sessions/${session.id}`);
  assert.equal(sessionDetail.data.rubric_version, 'v1');
});

test('ASR/LLM failures are visible and retryable without losing the transcript', async () => {
  const client = await loginClient('recruiter@demo.local');
  const session = await createReadySession(client, { candidate_name: '失败重试候选人' });
  const wav = Buffer.from('RIFF' + '0'.repeat(60));
  const upload = await client.request(`/api/sessions/${session.id}/audio?filename=retry.wav`, {
    method: 'POST',
    headers: { 'Content-Type': 'audio/wav' },
    body: wav,
  });
  assert.equal(upload.status, 201, upload.text);
  const originalAsr = app.config.asr.provider;
  const originalLlm = app.config.llm.provider;
  try {
    app.config.asr.provider = 'openai';
    const failedAsr = await client.request(`/api/sessions/${session.id}/transcribe`, { method: 'POST', body: {} });
    assert.equal(failedAsr.status, 503, failedAsr.text);
    const failedDetail = await client.request(`/api/sessions/${session.id}`);
    assert.equal(failedDetail.data.status, 'failed');
    assert.equal(failedDetail.data.last_error_stage, 'transcribe');
    assert.match(failedDetail.data.last_error, /ASR/);
    app.config.asr.provider = 'mock';
    const retry = await client.request(`/api/sessions/${session.id}/transcribe`, { method: 'POST', body: {} });
    assert.equal(retry.status, 200, retry.text);
    assert.equal(retry.data.status, 'transcript_ready');
    assert.equal(retry.data.last_error, null);
    app.config.llm.provider = 'openai';
    const failedEval = await client.request(`/api/sessions/${session.id}/evaluate`, { method: 'POST', body: {} });
    assert.equal(failedEval.status, 503, failedEval.text);
    const failedEvalDetail = await client.request(`/api/sessions/${session.id}`);
    assert.equal(failedEvalDetail.data.status, 'failed');
    assert.equal(failedEvalDetail.data.last_error_stage, 'evaluate');
    assert.ok(failedEvalDetail.data.transcript, 'transcript must be preserved for retry');
    app.config.llm.provider = 'mock';
    const retryEval = await client.request(`/api/sessions/${session.id}/evaluate`, { method: 'POST', body: {} });
    assert.equal(retryEval.status, 200, retryEval.text);
    assert.equal(retryEval.data.status, 'review');
    assert.equal(retryEval.data.last_error, null);
  } finally {
    app.config.asr.provider = originalAsr;
    app.config.llm.provider = originalLlm;
  }
});

test('audit log is append-only at the database layer', async () => {
  const rows = app.db.prepare('SELECT id FROM audit_logs LIMIT 1').all();
  assert.ok(rows.length > 0);
  assert.throws(() => {
    app.db.prepare('UPDATE audit_logs SET action = ? WHERE id = ?').run('tampered', rows[0].id);
  }, /append-only/);
  assert.throws(() => {
    app.db.prepare('DELETE FROM audit_logs WHERE id = ?').run(rows[0].id);
  }, /append-only/);
});

test('retention purges old sessions and keeps the append-only audit trail', async () => {
  const beforeSessions = app.db.prepare('SELECT COUNT(*) AS n FROM sessions').get().n;
  const beforeAudit = app.db.prepare('SELECT COUNT(*) AS n FROM audit_logs').get().n;
  assert.ok(beforeSessions > 0);
  const result = runRetention(app.db, app.config, new Date(Date.now() + 10 * 365 * 86_400_000));
  assert.ok(result.sessionsPurged >= beforeSessions);
  assert.equal(app.db.prepare('SELECT COUNT(*) AS n FROM sessions').get().n, 0);
  assert.ok(app.db.prepare('SELECT COUNT(*) AS n FROM audit_logs').get().n > beforeAudit);
});
