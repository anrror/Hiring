import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createApp } from '../src/server.js';
import { totpCode } from '../src/totp.js';

let app;
let base;
let tempDir;

function makeClient() {
  let cookie = '';
  let bearer = '';
  async function request(urlPath, { method = 'GET', body, headers = {} } = {}) {
    const h = { ...headers };
    if (cookie) h.cookie = cookie;
    if (bearer) h.authorization = `Bearer ${bearer}`;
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
    setBearer(token) { bearer = token; },
    async login(email, password = 'DemoPass123!', extra = {}) {
      const result = await request('/api/auth/login', { method: 'POST', body: { email, password, ...extra } });
      return result;
    },
  };
}

async function loginClient(email, password) {
  const client = makeClient();
  const result = await client.login(email, password);
  assert.equal(result.status, 200, `login failed for ${email}: ${result.text}`);
  return client;
}

async function grantAll(session) {
  const client = makeClient();
  const token = new URL(session.candidate_link).pathname.split('/').pop();
  const result = await client.request(`/api/public/consent/${token}`, {
    method: 'POST',
    body: { decision: 'grant', scopes: ['record', 'transcribe', 'ai_evaluate'] },
  });
  assert.equal(result.status, 200, result.text);
}

async function createReadySession(client, overrides = {}) {
  const created = await client.request('/api/sessions', {
    method: 'POST',
    body: { candidate_name: '测试候选人', job_title: '高级后端工程师', mode: 'video', rubric_id: 'rubric-a-general', ...overrides },
  });
  assert.equal(created.status, 201, created.text);
  await grantAll(created.data);
  return created.data;
}

before(async () => {
  tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'interviewos-hiring2-test-'));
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

test('sourcing agent works only from the tenant talent pool and requires human approval', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const job = (await recruiter.request('/api/jobs')).data.jobs.find((row) => row.title === '高级后端工程师');
  assert.ok(job);
  const before = (await recruiter.request('/api/talent')).data.talent.length;
  const created = await recruiter.request('/api/talent', {
    method: 'POST',
    body: { name: '人才库候选人', email: 'pool@example.invalid', headline: '后端工程师', skills: ['分布式', 'Go'], source: 'manual' },
  });
  assert.equal(created.status, 201, created.text);
  const afterCount = (await recruiter.request('/api/talent')).data.talent.length;
  assert.equal(afterCount, before + 1);

  const sourced = await recruiter.request(`/api/jobs/${job.id}/source`, { method: 'POST', body: {} });
  assert.equal(sourced.status, 200, sourced.text);
  assert.equal(sourced.data.agent, 'sourcing_agent');
  assert.equal(sourced.data.source, 'tenant_talent_pool_only');
  assert.equal(sourced.data.human_approval_required, true);
  assert.ok(Array.isArray(sourced.data.candidates));
  assert.ok(sourced.data.candidates.every((item) => item.outreach && item.why));

  const interviewer = await loginClient('interviewer@demo.local');
  const denied = await interviewer.request(`/api/jobs/${job.id}/source`, { method: 'POST', body: {} });
  assert.equal(denied.status, 403);
  const deniedPool = await interviewer.request('/api/talent');
  assert.equal(deniedPool.status, 403);
});

test('offer workflow requires approval and updates the application only on accept/decline', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const job = (await recruiter.request('/api/jobs')).data.jobs.find((row) => row.title === '高级后端工程师');
  const application = (await recruiter.request(`/api/jobs/${job.id}`)).data.pipeline[0];
  assert.ok(application);

  const created = await recruiter.request('/api/offers', {
    method: 'POST',
    body: { application_id: application.id, base_salary: 60000, bonus: 2, equity: '0.1%', start_date: new Date(Date.now() + 86400000).toISOString().slice(0, 10) },
  });
  assert.equal(created.status, 201, created.text);
  const offerId = created.data.id;
  assert.equal(created.data.status, 'draft');

  const earlySend = await recruiter.request(`/api/offers/${offerId}/send`, { method: 'POST', body: {} });
  assert.equal(earlySend.status, 409);

  assert.equal((await recruiter.request(`/api/offers/${offerId}/submit`, { method: 'POST', body: {} })).data.status, 'pending_approval');
  assert.equal((await recruiter.request(`/api/offers/${offerId}/approve`, { method: 'POST', body: {} })).data.status, 'approved');

  const locked = await recruiter.request(`/api/offers/${offerId}`, { method: 'PATCH', body: { base_salary: 1 } });
  assert.equal(locked.status, 409);

  assert.equal((await recruiter.request(`/api/offers/${offerId}/send`, { method: 'POST', body: {} })).data.status, 'sent');
  const accepted = await recruiter.request(`/api/offers/${offerId}/accept`, { method: 'POST', body: {} });
  assert.equal(accepted.status, 200, accepted.text);
  assert.equal(accepted.data.status, 'accepted');

  const pipeline = (await recruiter.request(`/api/jobs/${job.id}`)).data.pipeline;
  assert.equal(pipeline.find((row) => row.id === application.id).stage, 'hired');

  const interviewer = await loginClient('interviewer@demo.local');
  const denied = await interviewer.request('/api/offers', { method: 'POST', body: { application_id: application.id } });
  assert.equal(denied.status, 403);
});

test('interview scheduling proposal confirms into a real session with a consent link', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const job = (await recruiter.request('/api/jobs')).data.jobs.find((row) => row.title === '高级后端工程师');
  const pipeline = (await recruiter.request(`/api/jobs/${job.id}`)).data.pipeline;
  const application = pipeline.find((row) => row.stage !== 'hired' && row.stage !== 'rejected') || pipeline[0];
  const interviewer = (await recruiter.request('/api/users')).data.users.find((row) => row.role === 'interviewer');

  const proposed = await recruiter.request('/api/interview-proposals', {
    method: 'POST',
    body: { application_id: application.id, interviewer_id: interviewer.id, proposed_at: new Date(Date.now() + 2 * 86400000).toISOString(), duration_minutes: 45 },
  });
  assert.equal(proposed.status, 201, proposed.text);
  assert.equal(proposed.data.status, 'proposed');

  const confirmed = await recruiter.request(`/api/interview-proposals/${proposed.data.id}/confirm`, { method: 'POST', body: {} });
  assert.equal(confirmed.status, 200, confirmed.text);
  assert.equal(confirmed.data.proposal.status, 'confirmed');
  assert.ok(confirmed.data.session_id);
  assert.ok(confirmed.data.candidate_link.includes('/consent/'));

  const detail = await recruiter.request(`/api/sessions/${confirmed.data.session_id}`);
  assert.equal(detail.status, 200);
  assert.equal(detail.data.interviewer_id, interviewer.id);

  const interviewerClient = await loginClient('interviewer@demo.local');
  const also = await interviewerClient.request(`/api/sessions/${confirmed.data.session_id}`);
  assert.equal(also.status, 200, 'assigned interviewer must see the session');

  const again = await recruiter.request(`/api/interview-proposals/${proposed.data.id}/confirm`, { method: 'POST', body: {} });
  assert.equal(again.status, 409);
});

test('billing: cycle lines, invoice generation, payment, and revenue', async () => {
  const platform = await loginClient('platform@interviewos.local');
  const recruiter = await loginClient('recruiter@demo.local');

  const summary = await recruiter.request('/api/billing');
  assert.equal(summary.status, 200, summary.text);
  assert.ok(summary.data.lines.length >= 1);
  assert.ok(summary.data.total_cny > 0);
  assert.equal(summary.data.plan, 'AI Hiring OS · Business');

  const invoice = await platform.request('/api/platform/tenants/tenant-a/invoice', { method: 'POST', body: {} });
  assert.equal(invoice.status, 201, invoice.text);
  assert.equal(invoice.data.status, 'open');
  assert.ok(invoice.data.lines.length >= 1);
  assert.ok(invoice.data.total_cny > 0);

  const paid = await platform.request(`/api/platform/invoices/${invoice.data.id}/pay`, {
    method: 'POST',
    body: { payment_ref: 'BANK-REF-001' },
  });
  assert.equal(paid.status, 200, paid.text);
  assert.equal(paid.data.status, 'paid');
  const paidAgain = await platform.request(`/api/platform/invoices/${invoice.data.id}/pay`, { method: 'POST', body: {} });
  assert.equal(paidAgain.status, 409);

  const overview = await platform.request('/api/platform/overview');
  assert.equal(overview.status, 200);
  assert.ok(overview.data.revenue);
  assert.ok(overview.data.revenue.paid_cny > 0);

  const forbidden = await recruiter.request('/api/platform/invoices');
  assert.equal(forbidden.status, 403);
  assert.equal((await recruiter.request('/api/platform/tenants/tenant-a/invoice', { method: 'POST', body: {} })).status, 403);
});

test('quota enforcement: soft allows, hard blocks AI operations with 402', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const admin = await loginClient('admin@demo.local');
  const settings = await admin.request('/api/settings', { method: 'PATCH', body: { quota_enforcement: 'soft' } });
  assert.equal(settings.status, 200, settings.text);
  assert.equal(settings.data.quota_enforcement, 'soft');

  // Exhaust the tenant quota via the platform admin API.
  const platform = await loginClient('platform@interviewos.local');
  const lowered = await platform.request('/api/platform/tenants/tenant-a', {
    method: 'PATCH',
    body: { ai_hours: 0.1 },
  });
  assert.equal(lowered.status, 200, lowered.text);

  const softSession = await createReadySession(recruiter, { title: '软限额会话' });
  const soft = await recruiter.request(`/api/sessions/${softSession.id}/demo-transcribe`, { method: 'POST', body: {} });
  assert.equal(soft.status, 200, 'soft quota must not block');

  const hard = await admin.request('/api/settings', { method: 'PATCH', body: { quota_enforcement: 'hard' } });
  assert.equal(hard.status, 200);
  const hardSession = await createReadySession(recruiter, { title: '硬限额会话' });
  const blocked = await recruiter.request(`/api/sessions/${hardSession.id}/demo-transcribe`, { method: 'POST', body: {} });
  assert.equal(blocked.status, 402, blocked.text);
  assert.equal(blocked.data.error.code, 'AI_QUOTA_EXCEEDED');

  // Recruiter must not be able to change quota enforcement.
  const recruiterSetting = await recruiter.request('/api/settings', { method: 'PATCH', body: { quota_enforcement: 'soft' } });
  assert.equal(recruiterSetting.status, 403);

  // Restore for subsequent tests.
  await platform.request('/api/platform/tenants/tenant-a', { method: 'PATCH', body: { ai_hours: 1000 } });
  await admin.request('/api/settings', { method: 'PATCH', body: { quota_enforcement: 'soft' } });
});

test('MFA enrollment, login challenge, and disable', async () => {
  const user = makeClient();
  assert.equal((await user.login('admin@demo.local')).status, 200);
  const begin = await user.request('/api/auth/mfa/begin', { method: 'POST', body: {} });
  assert.equal(begin.status, 200, begin.text);
  assert.ok(begin.data.secret && begin.data.otpauth_url);

  const bad = await user.request('/api/auth/mfa/confirm', { method: 'POST', body: { code: '000000' } });
  assert.equal(bad.status, 400);

  const code = totpCode(begin.data.secret);
  const confirmed = await user.request('/api/auth/mfa/confirm', { method: 'POST', body: { code } });
  assert.equal(confirmed.status, 200, confirmed.text);
  assert.equal((await user.request('/api/auth/mfa')).data.enabled, true);

  const fresh = makeClient();
  const withoutCode = await fresh.login('admin@demo.local');
  assert.equal(withoutCode.status, 401);
  assert.equal(withoutCode.data.error.code, 'MFA_REQUIRED');
  const wrongCode = await fresh.login('admin@demo.local', 'DemoPass123!', { mfa_code: '000000' });
  assert.equal(wrongCode.status, 401);
  const ok = await fresh.login('admin@demo.local', 'DemoPass123!', { mfa_code: totpCode(begin.data.secret) });
  assert.equal(ok.status, 200, ok.text);

  const disable = await fresh.request('/api/auth/mfa/disable', { method: 'POST', body: {} });
  assert.equal(disable.status, 200);
  const after = makeClient();
  assert.equal((await after.login('admin@demo.local')).status, 200, 'login should work without MFA after disable');
});

test('API keys are scoped, hashed, usable as bearer credentials, and revocable', async () => {
  const admin = await loginClient('admin@demo.local');
  const created = await admin.request('/api/api-keys', {
    method: 'POST',
    body: { name: '测试集成', scopes: ['jobs:read'] },
  });
  assert.equal(created.status, 201, created.text);
  assert.ok(created.data.key.startsWith('ios_'));

  const keys = await admin.request('/api/api-keys');
  assert.equal(keys.status, 200);
  assert.equal(keys.data.keys.some((key) => key.id === created.data.id && key.key === undefined), true);

  const bearer = makeClient();
  bearer.setBearer(created.data.key);
  const me = await bearer.request('/api/me');
  assert.equal(me.status, 200, me.text);
  assert.equal(me.data.user.name, '林一');

  const jobs = await bearer.request('/api/jobs');
  assert.equal(jobs.status, 200);
  const deniedWrite = await bearer.request('/api/jobs', { method: 'POST', body: { title: '越权' } });
  assert.equal(deniedWrite.status, 403);
  assert.equal(deniedWrite.data.error.code, 'API_SCOPE_REQUIRED');
  const deniedAdmin = await bearer.request('/api/platform/overview');
  assert.equal(deniedAdmin.status, 403);

  const revoked = await admin.request(`/api/api-keys/${created.data.id}`, { method: 'DELETE' });
  assert.equal(revoked.status, 200);
  const afterRevoke = await bearer.request('/api/jobs');
  assert.equal(afterRevoke.status, 401);

  // Keys are stored hashed, not in plaintext.
  const row = app.db.prepare('SELECT key_hash FROM api_keys WHERE id = ?').get(created.data.id);
  assert.notEqual(row.key_hash, created.data.key);
  assert.equal(row.key_hash.length, 64);
});

test('SSO settings API validates configuration and never fakes login', async () => {
  const admin = await loginClient('admin@demo.local');
  const initial = await admin.request('/api/sso');
  assert.equal(initial.status, 200);
  assert.equal(initial.data.configured, false);
  assert.ok(initial.data.required_env.includes('SSO_CLIENT_SECRET'));

  const updated = await admin.request('/api/sso', {
    method: 'PATCH',
    body: { provider: 'okta', issuer: 'https://example.okta.com', client_id: 'abc', enforced: false },
  });
  assert.equal(updated.status, 200, updated.text);
  assert.equal(updated.data.provider, 'okta');
  assert.equal(updated.data.configured, false, 'missing client secret must remain unconfigured');
  assert.equal(updated.data.enforced, false);

  const recruiter = await loginClient('recruiter@demo.local');
  const denied = await recruiter.request('/api/sso', { method: 'PATCH', body: { enforced: true } });
  assert.equal(denied.status, 403);

  const observer = await loginClient('observer@demo.local');
  assert.equal((await observer.request('/api/sso')).status, 403);
  assert.equal((await observer.request('/api/api-keys')).status, 403);
});

test('ATS candidate import reports exact missing config and does not fake data', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const providers = await recruiter.request('/api/ats');
  assert.equal(providers.status, 200);
  const moka = providers.data.providers.find((provider) => provider.id === 'moka');
  assert.ok(moka.required.includes('MOKA_CANDIDATES_PATH'));
  const imported = await recruiter.request('/api/ats/greenhouse/candidates/import', { method: 'POST', body: {} });
  assert.equal(imported.status, 503);
  assert.equal(imported.data.error.code, 'ATS_NOT_CONFIGURED');
  const unknown = await recruiter.request('/api/ats/workday/candidates/import', { method: 'POST', body: {} });
  assert.equal(unknown.status, 400);
  const interviewer = await loginClient('interviewer@demo.local');
  const denied = await interviewer.request('/api/ats/greenhouse/candidates/import', { method: 'POST', body: {} });
  assert.equal(denied.status, 403);
});
