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
      assert.equal(result.status, 200, `login failed: ${result.text}`);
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
  tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'interviewos-selfhosted-test-'));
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

test('self-hosted careers page: public view, consent-gated apply, duplicate guard, source tracking', async () => {
  const publicClient = makeClient();
  const job = await publicClient.request('/api/public/careers/tenant-a/jobs/job-a-backend');
  assert.equal(job.status, 200, job.text);
  assert.equal(job.data.job.title, '高级后端工程师');
  assert.ok(job.data.privacy_notice.length > 10);

  const withoutConsent = await publicClient.request('/api/public/careers/tenant-a/jobs/job-a-backend/apply', {
    method: 'POST',
    body: { name: '公开申请人', email: 'public@example.invalid' },
  });
  assert.equal(withoutConsent.status, 400);
  assert.equal(withoutConsent.data.error.code, 'CONSENT_REQUIRED_PUBLIC');

  const applied = await publicClient.request('/api/public/careers/tenant-a/jobs/job-a-backend/apply', {
    method: 'POST',
    body: { name: '公开申请人', email: 'public@example.invalid', consent: 'granted', resume_text: '5 年后端经验' },
  });
  assert.equal(applied.status, 201, applied.text);
  assert.equal(applied.data.status, 'received');

  const duplicate = await publicClient.request('/api/public/careers/tenant-a/jobs/job-a-backend/apply', {
    method: 'POST',
    body: { name: '公开申请人', email: 'public@example.invalid', consent: 'granted' },
  });
  assert.equal(duplicate.status, 409);

  const recruiter = await loginClient('recruiter@demo.local');
  const applications = await recruiter.request('/api/applications?job=job-a-backend');
  assert.equal(applications.status, 200);
  const found = applications.data.applications.find((row) => row.candidate_name === '公开申请人');
  assert.ok(found);
  assert.equal(found.source, 'careers_page');

  // Non-recruiting jobs are not publicly visible.
  const draft = await publicClient.request('/api/public/careers/tenant-a/jobs/job-a-pm');
  assert.equal(draft.status, 404);
});

test('self-hosted OIDC: discovery, client registration, authorization code flow, one-time code', async () => {
  const admin = await loginClient('admin@demo.local');
  const discovery = await makeClient().request('/api/oidc/.well-known/openid-configuration');
  assert.equal(discovery.status, 200);
  assert.ok(discovery.data.authorization_endpoint.endsWith('/api/oidc/authorize'));

  const client = await admin.request('/api/oidc/clients', {
    method: 'POST',
    body: { redirect_uris: ['http://localhost:9999/callback'] },
  });
  assert.equal(client.status, 201, client.text);
  assert.ok(client.data.client_id.startsWith('ios_'));
  assert.ok(client.data.client_secret);

  const authorize = await makeClient().request(
    `/api/oidc/authorize?response_type=code&client_id=${client.data.client_id}&redirect_uri=${encodeURIComponent('http://localhost:9999/callback')}&scope=openid%20profile&state=xyz`,
  );
  assert.equal(authorize.status, 200, authorize.text);
  assert.equal(authorize.data.login_action, 'http://test.local/api/oidc/authorize');

  const codeResult = await admin.request('/api/oidc/authorize', {
    method: 'POST',
    body: {
      client_id: client.data.client_id,
      redirect_uri: 'http://localhost:9999/callback',
      scope: 'openid profile',
      state: 'xyz',
      nonce: 'n-1',
    },
  });
  assert.equal(codeResult.status, 200, codeResult.text);
  assert.ok(codeResult.data.code);

  const token = await makeClient().request('/api/oidc/token', {
    method: 'POST',
    body: {
      grant_type: 'authorization_code',
      client_id: client.data.client_id,
      client_secret: client.data.client_secret,
      code: codeResult.data.code,
      redirect_uri: 'http://localhost:9999/callback',
    },
  });
  assert.equal(token.status, 200, token.text);
  assert.ok(token.data.access_token);
  assert.equal(token.data.user.email, 'admin@demo.local');

  const replay = await makeClient().request('/api/oidc/token', {
    method: 'POST',
    body: {
      client_id: client.data.client_id,
      client_secret: client.data.client_secret,
      code: codeResult.data.code,
      redirect_uri: 'http://localhost:9999/callback',
    },
  });
  assert.equal(replay.status, 400);

  const badSecret = await admin.request('/api/oidc/clients', {
    method: 'POST',
    body: { redirect_uris: ['ftp://bad'] },
  });
  assert.equal(badSecret.status, 400);

  const recruiter = await loginClient('recruiter@demo.local');
  assert.equal((await recruiter.request('/api/oidc/clients')).status, 403);
});

test('SCIM-like directory: token-protected users list/create; password unusable for SCIM-created user', async () => {
  const admin = await loginClient('admin@demo.local');
  const tokenResult = await admin.request('/api/scim/token', { method: 'POST', body: {} });
  assert.equal(tokenResult.status, 200, tokenResult.text);
  const token = tokenResult.data.token;
  assert.ok(token.startsWith('ios_scim_'));

  const anonymous = await makeClient().request('/api/scim/v2/Users');
  assert.equal(anonymous.status, 401);

  const listed = await makeClient().request('/api/scim/v2/Users', { headers: { authorization: `Bearer ${token}` } });
  assert.equal(listed.status, 200, listed.text);
  assert.ok(listed.data.Resources.some((user) => user.userName === 'admin@demo.local'));

  const created = await makeClient().request('/api/scim/v2/Users', {
    method: 'POST',
    headers: { authorization: `Bearer ${token}` },
    body: { userName: 'scim-user@demo.local', name: { formatted: 'SCIM 用户' }, roles: [{ value: 'interviewer' }] },
  });
  assert.equal(created.status, 201, created.text);

  // SCIM-created users cannot log in with the demo password.
  const attempt = await makeClient().request('/api/auth/login', {
    method: 'POST',
    body: { email: 'scim-user@demo.local', password: 'DemoPass123!' },
  });
  assert.equal(attempt.status, 401);

  const rotated = await admin.request('/api/scim/token/rotate', { method: 'POST', body: {} });
  assert.equal(rotated.status, 200);
  const oldToken = await makeClient().request('/api/scim/v2/Users', { headers: { authorization: `Bearer ${token}` } });
  assert.equal(oldToken.status, 401);
});

test('self-hosted payment intent + ledger + refund, with role boundaries', async () => {
  // Platform generates an invoice for tenant-a.
  const platform = await loginClient('platform@interviewos.local');
  const invoice = await platform.request('/api/platform/tenants/tenant-a/invoice', { method: 'POST', body: {} });
  assert.equal(invoice.status, 201, invoice.text);

  const recruiter = await loginClient('recruiter@demo.local');
  const intent = await recruiter.request(`/api/invoices/${invoice.data.id}/payment-intents`, {
    method: 'POST',
    body: { method: 'bank_transfer' },
  });
  assert.equal(intent.status, 201, intent.text);
  assert.equal(intent.data.status, 'open');
  assert.ok(intent.data.amount_cny > 0);

  // Recruiter cannot confirm payment; only tenant admin can.
  const denied = await recruiter.request(`/api/payment-intents/${intent.data.id}/confirm`, {
    method: 'POST',
    body: { reference: 'RECRUITER-REF' },
  });
  assert.equal(denied.status, 403);

  const admin = await loginClient('admin@demo.local');
  const confirmed = await admin.request(`/api/payment-intents/${intent.data.id}/confirm`, {
    method: 'POST',
    body: { reference: 'BANK-REF-001' },
  });
  assert.equal(confirmed.status, 200, confirmed.text);
  assert.equal(confirmed.data.invoice.status, 'paid');

  const ledger = await admin.request('/api/payments');
  assert.equal(ledger.status, 200);
  assert.ok(ledger.data.payments.some((payment) => payment.id === confirmed.data.payment.id));
  assert.ok(ledger.data.ledger.some((entry) => entry.entry_type === 'payment'));

  const refund = await admin.request(`/api/payments/${confirmed.data.payment.id}/refund`, {
    method: 'POST',
    body: { amount_cny: 100, reason: '测试退款' },
  });
  assert.equal(refund.status, 200, refund.text);
  const afterRefund = await admin.request('/api/payments');
  assert.ok(afterRefund.data.refunds.some((row) => row.id === refund.data.id));
  assert.ok(afterRefund.data.ledger.some((entry) => entry.entry_type === 'refund'));

  // Platform admin cannot use tenant billing APIs (scoped to platform).
  const platformBlocked = await platform.request('/api/payments');
  assert.equal(platformBlocked.status, 403);
});

test('local notification outbox + interview invite creates consent link', async () => {
  const recruiter = await loginClient('recruiter@demo.local');
  const applications = await recruiter.request('/api/applications?job=job-a-backend');
  const application = applications.data.applications.find((row) => row.stage !== 'hired') || applications.data.applications[0];
  assert.ok(application);

  const invite = await recruiter.request(`/api/applications/${application.id}/interview-invite`, {
    method: 'POST',
    body: {},
  });
  assert.equal(invite.status, 201, invite.text);
  assert.ok(invite.data.candidate_link.includes('/consent/'));
  assert.equal(invite.data.notification.status, 'queued');
  assert.equal(invite.data.notification.template, 'interview_consent_link');

  const list = await recruiter.request('/api/notifications');
  assert.equal(list.status, 200);
  assert.ok(list.data.notifications.some((row) => row.id === invite.data.notification.id));

  const sent = await recruiter.request(`/api/notifications/${invite.data.notification.id}/sent`, { method: 'POST', body: {} });
  assert.equal(sent.status, 200);
  assert.equal(sent.data.status, 'sent');

  const interviewer = await loginClient('interviewer@demo.local');
  assert.equal((await interviewer.request('/api/notifications')).status, 403);

  const observed = await makeClient().request(`/api/public/consent/${invite.data.candidate_link.split('/').pop()}`);
  assert.equal(observed.status, 200, 'invite consent link must resolve');
});
