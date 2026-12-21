import { getConfig } from '../src/config.js';
import { createDb } from '../src/db.js';
import { createSession, getSessionForUser } from '../src/services.js';

/**
 * Role review against the AI Hiring OS foundation.
 * Prints observed HTTP/API behaviour and exits non-zero when a regression is found.
 * No candidate content is printed.
 */
const config = getConfig();
const { db } = createDb({ dataDir: config.dataDir, demoPassword: config.demoPassword, seed: true });

const results = [];
function record(role, action, status, expected, note = '') {
  results.push({ role, action, status, expected, ok: status === expected, note });
}

async function makeClient(base, email) {
  let cookie = '';
  async function request(path, { method = 'GET', body } = {}) {
    const headers = {};
    if (cookie) headers.cookie = cookie;
    let payload = body;
    if (body && typeof body !== 'string') {
      payload = JSON.stringify(body);
      headers['Content-Type'] = 'application/json';
    }
    const response = await fetch(base + path, { method, headers, body: payload });
    const setCookies = response.headers.getSetCookie?.() || [];
    if (setCookies.length) cookie = setCookies[0].split(';')[0];
    const text = await response.text();
    let data = {};
    try {
      data = text ? JSON.parse(text) : {};
    } catch {
      data = { raw: text };
    }
    return { status: response.status, data };
  }
  await request('/api/auth/login', {
    method: 'POST',
    body: { email, password: config.demoPassword },
  });
  return request;
}

const start = db
  .prepare(
    "SELECT id FROM sessions WHERE tenant_id = 'tenant-a' AND (interviewer_id = 'u-a-interviewer' OR created_by = 'u-a-interviewer') LIMIT 1",
  )
  .get();

// The reviewer needs one session the interviewer legitimately owns; create it if absent.
let targetSession = start?.id;
if (!targetSession) {
  const recruiter = db
    .prepare("SELECT u.*, t.name AS tenant_name FROM users u JOIN tenants t ON t.id = u.tenant_id WHERE u.email = 'recruiter@demo.local'")
    .get();
  targetSession = createSession(db, config, recruiter, {
    title: '角色评审：权限检查',
    candidate_name: '角色评审候选人',
    job_title: '高级后端工程师',
    mode: 'video',
    rubric_id: 'rubric-a-general',
    interviewer_id: 'u-a-interviewer',
  }).id;
}

const host = config.host === '0.0.0.0' ? '127.0.0.1' : config.host;
const base = `http://${host}:${config.port}`;

// The review assumes the app is running on the configured port.
const platform = await makeClient(base, 'platform@interviewos.local');
const admin = await makeClient(base, 'admin@demo.local');
const recruiter = await makeClient(base, 'recruiter@demo.local');
const interviewer = await makeClient(base, 'interviewer@demo.local');
const observer = await makeClient(base, 'observer@demo.local');
const auditor = await makeClient(base, 'auditor@demo.local');

record('platform', 'GET /api/platform/overview', (await platform('/api/platform/overview')).status, 200);
record('platform', 'GET /api/platform/plans', (await platform('/api/platform/plans')).status, 200);
record('platform', 'GET /api/platform/overview as tenant admin', (await admin('/api/platform/overview')).status, 403);
record('platform', 'PATCH subscription as tenant admin', (await admin('/api/platform/tenants/tenant-a', { method: 'PATCH', body: { seats: 1 } })).status, 403);

record('admin', 'POST /api/sessions allowed', (await admin('/api/sessions', { method: 'POST', body: { candidate_name: '管理员创建', job_title: '测试', mode: 'video', rubric_id: 'rubric-a-general' } })).status, 201);
record('admin', 'GET /api/usage', (await admin('/api/usage')).status, 200);
record('admin', 'GET /api/audit', (await admin('/api/audit')).status, 200);

record('recruiter', 'GET /api/jobs', (await recruiter('/api/jobs')).status, 200);
record('recruiter', 'POST /api/sessions allowed', (await recruiter('/api/sessions', { method: 'POST', body: { candidate_name: '招聘官创建', job_title: '测试', mode: 'video', rubric_id: 'rubric-a-general' } })).status, 201);
record('recruiter', 'POST /api/agents/job-intake', (await recruiter('/api/agents/job-intake', { method: 'POST', body: { brief: '角色评审：3 年经验后端，上海，2 HC' } })).status, 200);
record('recruiter', 'GET /api/hiring-memory', (await recruiter('/api/hiring-memory')).status, 200);

record('interviewer', 'POST /api/sessions forbidden', (await interviewer('/api/sessions', { method: 'POST', body: { candidate_name: '越权', job_title: '测试', mode: 'video', rubric_id: 'rubric-a-general' } })).status, 403);
record('interviewer', 'POST /api/jobs forbidden', (await interviewer('/api/jobs', { method: 'POST', body: { title: '越权职位' } })).status, 403);
record('interviewer', 'GET /api/usage forbidden', (await interviewer('/api/usage')).status, 403);
record('interviewer', 'GET /api/jobs allowed', (await interviewer('/api/jobs')).status, 200);
record('interviewer', 'GET own session', (await interviewer(`/api/sessions/${targetSession}`)).status, targetSession ? 200 : 403);

record('observer', 'POST /api/sessions forbidden', (await observer('/api/sessions', { method: 'POST', body: { candidate_name: '越权', job_title: '测试', mode: 'video', rubric_id: 'rubric-a-general' } })).status, 403);
record('observer', 'GET /api/usage forbidden', (await observer('/api/usage')).status, 403);
record('observer', 'GET uninvited session forbidden', (await observer(`/api/sessions/${targetSession}`)).status, 403);
record('observer', 'POST /api/copilot forbidden', (await observer('/api/copilot', { method: 'POST', body: { question: '测试' } })).status, 403);

record('auditor', 'GET /api/audit', (await auditor('/api/audit')).status, 200);
record('auditor', 'GET /api/audit/export', (await auditor('/api/audit/export')).status, 200);
record('auditor', 'GET /api/sessions allowed but empty', (await auditor('/api/sessions')).status, 200);
record('auditor', 'POST /api/jobs forbidden', (await auditor('/api/jobs', { method: 'POST', body: { title: '越权职位' } })).status, 403);

const failed = results.filter((r) => !r.ok);
console.log(JSON.stringify({ summary: { total: results.length, failed: failed.length }, failed, results }, null, 2));
void getSessionForUser;
if (failed.length) process.exitCode = 1;
db.close();
