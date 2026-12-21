import fs from 'node:fs';
import path from 'node:path';

const CDP = 'http://127.0.0.1:9222';
const BASE = process.env.BASE_URL || 'http://127.0.0.1:3000';
const shots = path.resolve('data/screenshots');
fs.mkdirSync(shots, { recursive: true });
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function getPage() {
  const pages = await (await fetch(`${CDP}/json/list`)).json();
  return pages.find((p) => p.type === 'page' && p.url === 'about:blank') || pages.find((p) => p.type === 'page');
}
const page = await getPage();
if (!page) throw new Error('no page');
const ws = new WebSocket(page.webSocketDebuggerUrl);
let seq = 0;
const pending = new Map();
const events = [];
ws.addEventListener('message', (event) => {
  const msg = JSON.parse(event.data);
  if (msg.id) {
    const resolver = pending.get(msg.id);
    if (resolver) {
      pending.delete(msg.id);
      msg.error ? resolver.reject(new Error(JSON.stringify(msg.error))) : resolver.resolve(msg.result);
    }
  } else {
    events.push(msg);
  }
});
await new Promise((resolve, reject) => {
  ws.addEventListener('open', resolve, { once: true });
  ws.addEventListener('error', reject, { once: true });
});
function send(method, params = {}) {
  const id = ++seq;
  return new Promise((resolve, reject) => {
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
}
async function evaluate(expression) {
  const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture: true });
  if (result.exceptionDetails) {
    throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'evaluation failed');
  }
  return result.result?.value;
}
async function waitFor(selector, timeout = 12000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    if (await evaluate(`!!document.querySelector(${JSON.stringify(selector)})`)) return;
    await sleep(150);
  }
  throw new Error(`Timed out waiting for ${selector}`);
}
async function waitForText(text, timeout = 12000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    if (await evaluate(`document.body.innerText.includes(${JSON.stringify(text)})`)) return;
    await sleep(150);
  }
  throw new Error(`Timed out waiting for text: ${text}`);
}
async function screenshot(name) {
  const result = await send('Page.captureScreenshot', { format: 'png' });
  const file = path.join(shots, name);
  fs.writeFileSync(file, Buffer.from(result.data, 'base64'));
  console.log('screenshot', file);
}
async function setValue(selector, value) {
  const ok = await evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; el.value = ${JSON.stringify(value)}; el.dispatchEvent(new Event('input', { bubbles: true })); el.dispatchEvent(new Event('change', { bubbles: true })); return true; })()`);
  if (!ok) throw new Error(`Cannot set ${selector}`);
}
async function login(email) {
  await send('Network.clearBrowserCookies');
  await send('Page.navigate', { url: `${BASE}/login` });
  await sleep(600);
  await waitFor('#login-form');
  await setValue('#login-email', email);
  await setValue('#login-password', 'DemoPass123!');
  await evaluate("document.querySelector('#login-form button[type=submit]').click(); true");
  await sleep(1200);
}

await send('Page.enable');
await send('Runtime.enable');
await send('Log.enable');
await send('Network.enable');
await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1000, deviceScaleFactor: 1, mobile: false });

// Platform admin: tenant operations first.
await login('platform@interviewos.local');
await waitForText('平台经营');
await waitForText('租户用量');
const platformUrl = await evaluate('location.pathname');
console.log('platform url', platformUrl);
await screenshot('31-platform-overview.png');
await evaluate("document.querySelector('a[href=\"/platform/tenants/tenant-a\"]').click(); true");
await waitForText('套餐与订阅');
const tenantDetailUrl = await evaluate('location.pathname');
console.log('platform tenant detail', tenantDetailUrl);
await screenshot('32-platform-tenant.png');
await send('Page.navigate', { url: `${BASE}/platform/audit` });
await sleep(700);
await waitForText('平台审计');
await screenshot('33-platform-audit.png');

// Recruiter: AI Hiring Desk.
await login('recruiter@demo.local');
await send('Page.navigate', { url: `${BASE}/ai-desk` });
await sleep(700);
await waitFor('#ai-intake-brief');
await evaluate("document.querySelector('#ai-intake-brief').value = '招一个 3 年经验的后端工程师，重点看分布式和 ownership，上海，2 个 HC，Q1 到岗。'; true");
await evaluate("document.querySelector('#ai-intake-submit').click(); true");
await waitForText('等待你确认', 20000);
await screenshot('34-ai-hiring-desk.png');
// Approve should navigate to jobs.
const approveButtons = await evaluate("document.querySelectorAll('[data-ai-approve]').length");
console.log('approve buttons', approveButtons);
if (approveButtons) {
  await evaluate("document.querySelector('[data-ai-approve]').click(); true");
  await sleep(900);
  await waitForText('职位与发布');
  await screenshot('35-jobs.png');
}
await send('Page.navigate', { url: `${BASE}/usage` });
await sleep(700);
await waitForText('用量与账单');
await screenshot('36-tenant-usage.png');
await send('Page.navigate', { url: `${BASE}/hiring-memory` });
await sleep(700);
await waitForText('Hiring Memory');
await screenshot('37-hiring-memory.png');

// Interviewer: must not see create-session or Job Intake.
await login('interviewer@demo.local');
await waitForText('AI Hiring Desk');
await send('Page.navigate', { url: `${BASE}/ai-desk` });
await sleep(600);
const interviewerCreate = await evaluate("({ submit: !!document.querySelector('#ai-intake-submit'), navJobs: !!document.querySelector('a[href=\"/jobs\"]') })");
console.log('interviewer ai desk controls', JSON.stringify(interviewerCreate));

// Observer: no sessions, no AI desk.
await login('observer@demo.local');
await sleep(600);
await send('Page.navigate', { url: `${BASE}/sessions` });
await sleep(700);
const observerCreate = await evaluate("({ create: !!document.querySelector('#new-session'), navAi: !!document.querySelector('a[href=\"/ai-desk\"]') })");
console.log('observer controls', JSON.stringify(observerCreate));

// Recruiter: screening agent on a real application.
await login('recruiter@demo.local');
await send('Page.navigate', { url: `${BASE}/jobs` });
await sleep(700);
await waitForText('高级后端工程师');
await evaluate("document.querySelector('a[href^=\"/jobs/\"][data-link]').click(); true");
await sleep(800);
await waitForText('候选人流程');
const screenButtons = await evaluate("document.querySelectorAll('[data-ai-screen]').length");
console.log('screening buttons', screenButtons);
if (screenButtons) {
  await evaluate("document.querySelector('[data-ai-screen]').click(); true");
  await waitForText('Screening Agent', 20000);
  await screenshot('39-screening-agent.png');
}

// Auditor: audit page only, with export.
await login('auditor@demo.local');
await sleep(700);
await waitForText('审计日志');
const auditorControls = await evaluate("({ exportLink: !!document.querySelector('a[href^=\"/api/audit/export\"]'), filter: !!document.querySelector('#audit-filter'), navAi: !!document.querySelector('a[href=\"/ai-desk\"]') })");
console.log('auditor controls', JSON.stringify(auditorControls));
await screenshot('38-auditor.png');

const issues = events.filter((e) => e.method === 'Runtime.exceptionThrown' || (e.method === 'Log.entryAdded' && ['error', 'warning'].includes(e.params.entry.level)));
console.log('console/runtime issues', issues.length);
for (const issue of issues.slice(0, 8)) console.log(JSON.stringify(issue.params));
ws.close();
setTimeout(() => process.exit(issues.length ? 1 : 0), 150);
