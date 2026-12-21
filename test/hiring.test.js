import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createApp } from '../src/server.js';

let app;
let base;
let tempDir;

function makeClient() {
  let cookie = '';
  async function request(urlPath, { method = 'GET', body, headers = {} } = {}) {
    const h = { ...headers };
    if (cookie) h.cookie = cookie;
    let payload = body;
    if (body && !Buffer.isBuffer(body) && typeof body !== 'string') {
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

async function loginClient(email) {
  const client = makeClient();
  await client.login(email);
  return client;
}

before(async () => {
  tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'interviewos-hiring-test-'));
  app = createApp({
    config: {
      DATA_DIR: tempDir,
      PUBLIC_BASE_URL: 'http://test.local',
      ASR_PROVIDER: 'mock',
      LLM_PROVIDER: 'mock',
      ENABLE_DEMO_ENDPOINTS: 'true',
    },
  });
  await new Promise((resolve) => app.server.listen(0, '127.0.0.1', resolve));
  base = `http://127.0.0.1:${app.server.address().port}`;
});

after(async () => {
  await app.close();
  if (tempDir) fs.rmSync(tempDir, { recursive: true, force: true });
});

test('platform admin can see tenant operations and usage, not candidate content', async () => {
  const platform = await loginClient('platform@interviewos.local');
  const overview = await platform.request('/api/platform/overview');
  assert.equal(overview.status, 200, overview.text);
  assert.ok(overview.data.tenants.total >= 2);
  assert.ok(overview.data.rows.some((row) => row.name === '星河科技'));
  assert.ok(overview.data.arr_proxy_cny > 0);
  assert.equal(JSON.stringify(overview.data).includes('陈屿'), false, 'platform overview must not leak candidate content');

  const detail = await platform.request('/api/platform/tenants/tenant-a');
  assert.equal(detail.status, 200);
  assert.ok(detail.data.counts.jobs >= 1);
  assert.equal(JSON.stringify(detail.data).includes('陈屿'), false);

  const plans = await platform.request('/api/platform/plans');
  assert.equal(plans.status, 200);
  assert.ok(plans.data.plans.length >= 6);
  assert.ok(plans.data.plans.some((plan) => plan.code === 'ai-team'));

  const updated = await platform.request('/api/platform/tenants/tenant-b', {
    method: 'PATCH',
    body: { plan_id: 'plan-ai-business', seats: 20 },
  });
  assert.equal(updated.status, 200, updated.text);
  assert.equal(updated.data.plan.code, 'ai-business');
  assert.equal(updated.data.seats.limit, 20);

  const tenantAdmin = await loginClient('admin@demo.local');
  const forbidden = await tenantAdmin.request('/api/platform/overview');
  assert.equal(forbidden.status, 403);
  const patch = await tenantAdmin.request('/api/platform/tenants/tenant-a', {
    method: 'PATCH',
    body: { seats: 999 },
  });
  assert.equal(patch.status, 403);
});

test('recruiter can create, approve, publish, and staff a hiring pipeline; limits enforced', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const overview = await recruiter.request('/api/hiring/overview');
  assert.equal(overview.status, 200, overview.text);
  assert.ok(overview.data.jobs >= 2);

  const created = await recruiter.request('/api/jobs', {
    method: 'POST',
    body: {
      title: '测试开发工程师',
      dept: '质量部',
      location: '上海',
      headcount: 1,
      rubric_id: 'rubric-a-tech',
      requirements: ['3 年以上测试经验'],
    },
  });
  assert.equal(created.status, 201, created.text);
  const jobId = created.data.id;
  assert.equal(created.data.approval_status, 'pending_approval');

  const earlyPublish = await recruiter.request(`/api/jobs/${jobId}/publish`, {
    method: 'POST',
    body: { channel_id: 'channel-tenant-a-site' },
  });
  assert.equal(earlyPublish.status, 409);

  const approved = await recruiter.request(`/api/jobs/${jobId}`, {
    method: 'PATCH',
    body: { approval_status: 'approved', status: 'recruiting' },
  });
  assert.equal(approved.status, 200);
  assert.equal(approved.data.approval_status, 'approved');

  const published = await recruiter.request(`/api/jobs/${jobId}/publish`, {
    method: 'POST',
    body: { channel_id: 'channel-tenant-a-site' },
  });
  assert.equal(published.status, 201, published.text);
  assert.equal(published.data.posting.status, 'published');

  const unconnected = await recruiter.request(`/api/jobs/${jobId}/publish`, {
    method: 'POST',
    body: { channel_id: 'channel-tenant-a-boss' },
  });
  assert.equal(unconnected.status, 400);
  assert.equal(unconnected.data.error.code, 'CHANNEL_NOT_CONNECTED');

  const connected = await recruiter.request('/api/channels/channel-tenant-a-boss/connect', {
    method: 'POST',
    body: {},
  });
  assert.equal(connected.status, 400);
  assert.equal(connected.data.error.code, 'CHANNEL_API_REQUIRED');

  const app1 = await recruiter.request('/api/applications', {
    method: 'POST',
    body: { job_id: jobId, name: '候选人甲', email: 'a@example.invalid', source: '官网' },
  });
  assert.equal(app1.status, 201, app1.text);
  const dup = await recruiter.request('/api/applications', {
    method: 'POST',
    body: { job_id: jobId, name: '候选人甲', email: 'a@example.invalid', source: '官网' },
  });
  assert.equal(dup.status, 409);
  const moved = await recruiter.request(`/api/applications/${app1.data.id}`, {
    method: 'PATCH',
    body: { stage: 'interview' },
  });
  assert.equal(moved.status, 200);
  assert.equal(moved.data.stage, 'interview');

  const interviewer = await loginClient('interviewer@demo.local');
  const forbidden = await interviewer.request('/api/jobs', {
    method: 'POST',
    body: { title: '越权职位' },
  });
  assert.equal(forbidden.status, 403);
  const forbiddenApp = await interviewer.request('/api/applications', {
    method: 'POST',
    body: { job_id: jobId, name: '越权候选人' },
  });
  assert.equal(forbiddenApp.status, 403);
});

test('job intake agent drafts a plan, requires approval, and creates a job', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const intake = await recruiter.request('/api/agents/job-intake', {
    method: 'POST',
    body: { brief: '招一个 3 年经验的后端工程师，重点看分布式和 ownership，上海，2 个 HC，Q1 到岗。' },
  });
  assert.equal(intake.status, 200, intake.text);
  assert.equal(intake.data.agent, 'job_intake');
  assert.ok(intake.data.jobs.length >= 1);
  assert.equal(intake.data.jobs[0].title, '高级后端工程师');
  assert.equal(intake.data.needs_approval, true);
  const runId = intake.data.run_id;

  const before = await recruiter.request('/api/jobs');
  const approve = await recruiter.request(`/api/agent-runs/${runId}/approve`, {
    method: 'POST',
    body: { title: 'Agent 创建的后端工程师' },
  });
  assert.equal(approve.status, 200, approve.text);
  assert.equal(approve.data.status, 'approved');
  const after = await recruiter.request('/api/jobs');
  assert.equal(after.data.jobs.length, before.data.jobs.length + 1);
  assert.ok(after.data.jobs.some((job) => job.title === 'Agent 创建的后端工程师'));

  const again = await recruiter.request(`/api/agent-runs/${runId}/approve`, {
    method: 'POST',
    body: {},
  });
  assert.equal(again.status, 409);

  const runs = await recruiter.request('/api/agent-runs');
  assert.equal(runs.status, 200);
  assert.ok(runs.data.runs.some((run) => run.id === runId && run.agent === 'job_intake'));

  const interviewer = await loginClient('interviewer@demo.local');
  const denied = await interviewer.request('/api/agents/job-intake', {
    method: 'POST',
    body: { brief: '越权' },
  });
  assert.equal(denied.status, 403);
});

test('hiring memory and candidate brief are tenant-scoped and evidence-linked', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const memory = await recruiter.request('/api/hiring-memory');
  assert.equal(memory.status, 200);
  assert.ok(memory.data.memory.some((item) => item.kind === 'rubric_standard'));

  const created = await recruiter.request('/api/hiring-memory', {
    method: 'POST',
    body: { kind: 'evidence_rule', title: '证据规则', content: '没有原话证据不得给分。' },
  });
  assert.equal(created.status, 201, created.text);
  const updated = await recruiter.request(`/api/hiring-memory/${created.data.id}`, {
    method: 'PATCH',
    body: { active: false },
  });
  assert.equal(updated.status, 200);
  assert.equal(updated.data.active, false);

  const interviewer = await loginClient('interviewer@demo.local');
  const denied = await interviewer.request('/api/hiring-memory', {
    method: 'POST',
    body: { kind: 'note', title: '越权', content: 'x' },
  });
  assert.equal(denied.status, 403);

  const createdSession = await recruiter.request('/api/sessions', {
    method: 'POST',
    body: { candidate_name: '简报候选人', job_title: '高级后端工程师', mode: 'video', rubric_id: 'rubric-a-tech' },
  });
  assert.equal(createdSession.status, 201, createdSession.text);
  const session = createdSession.data;

  const brief = await recruiter.request(`/api/sessions/${session.id}/brief`, { method: 'POST', body: {} });
  assert.equal(brief.status, 200, brief.text);
  assert.equal(brief.data.agent, 'review_agent');
  assert.equal(brief.data.human_review_required, true);
  assert.ok(brief.data.bundle.highlights.length >= 1);
  assert.ok(brief.data.bundle.highlights.every((item) => typeof item.quote === 'string' && item.quote.length > 0));
  assert.ok(brief.data.bundle.followups.length >= 1);

  const otherAdmin = await loginClient('admin@other.local');
  const cross = await otherAdmin.request(`/api/sessions/${session.id}/brief`, { method: 'POST', body: {} });
  assert.equal(cross.status, 404);
});

test('screening agent drafts matches and gaps without changing stage', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const applications = await recruiter.request('/api/applications');
  assert.equal(applications.status, 200);
  const application = applications.data.applications[0];
  assert.ok(application, 'seeded application should exist');
  const before = application.stage;
  const result = await recruiter.request(`/api/applications/${application.id}/screen`, {
    method: 'POST',
    body: {},
  });
  assert.equal(result.status, 200, result.text);
  assert.equal(result.data.agent, 'screening_agent');
  assert.equal(result.data.human_review_required, true);
  assert.ok(Array.isArray(result.data.screening.matches));
  assert.ok(Array.isArray(result.data.screening.gaps));
  const after = await recruiter.request('/api/applications');
  assert.equal(after.data.applications.find((row) => row.id === application.id).stage, before, 'screening must not move the application');
  const interviewer = await loginClient('interviewer@demo.local');
  const denied = await interviewer.request(`/api/applications/${application.id}/screen`, { method: 'POST', body: {} });
  assert.equal(denied.status, 403);
});

test('ATS connectors expose exact missing configuration and never fake success', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const providers = await recruiter.request('/api/ats');
  assert.equal(providers.status, 200);
  const greenhouse = providers.data.providers.find((provider) => provider.id === 'greenhouse');
  assert.equal(greenhouse.configured, false);
  assert.deepEqual(greenhouse.required, ['GREENHOUSE_CLIENT_ID', 'GREENHOUSE_CLIENT_SECRET', 'GREENHOUSE_USER_ID']);
  const sync = await recruiter.request('/api/ats/greenhouse/sync', { method: 'POST', body: {} });
  assert.equal(sync.status, 503);
  assert.equal(sync.data.error.code, 'ATS_NOT_CONFIGURED');
  const unknown = await recruiter.request('/api/ats/workday/sync', { method: 'POST', body: {} });
  assert.equal(unknown.status, 400);
  const interviewer = await loginClient('interviewer@demo.local');
  const denied = await interviewer.request('/api/ats/greenhouse/sync', { method: 'POST', body: {} });
  assert.equal(denied.status, 403);
});

test('usage metering, quota signals, and tenant admin isolation', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const usage = await recruiter.request('/api/usage');
  assert.equal(usage.status, 200, usage.text);
  assert.equal(usage.data.plan.code, 'ai-business');
  assert.ok(usage.data.ai_hours.limit >= 1000);
  assert.ok(usage.data.ai_hours.used >= 0);
  assert.ok(Array.isArray(usage.data.usage));

  const admin = await loginClient('admin@demo.local');
  const adminUsage = await admin.request('/api/usage');
  assert.equal(adminUsage.status, 200);

  const interviewer = await loginClient('interviewer@demo.local');
  const denied = await interviewer.request('/api/usage');
  assert.equal(denied.status, 403);

  const observer = await loginClient('observer@demo.local');
  const observedCreate = await observer.request('/api/sessions', {
    method: 'POST',
    body: { candidate_name: '观察员', job_title: '测试', mode: 'video', rubric_id: 'rubric-a-general' },
  });
  assert.equal(observedCreate.status, 403);

  const copilot = await recruiter.request('/api/copilot', {
    method: 'POST',
    body: { question: '哪个职位最需要我关注？' },
  });
  assert.equal(copilot.status, 200, copilot.text);
  assert.ok(copilot.data.answer.includes('AI 小时'));
  assert.ok(copilot.data.citations.length >= 1);
  const observerCopilot = await observer.request('/api/copilot', {
    method: 'POST',
    body: { question: '测试' },
  });
  assert.equal(observerCopilot.status, 403);
});
