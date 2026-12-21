import fs from 'node:fs';
import path from 'node:path';

const CDP = 'http://127.0.0.1:9222';
const BASE = process.env.BASE_URL || 'http://127.0.0.1:3000';
const shots = path.resolve('data/screenshots');
fs.mkdirSync(shots, { recursive: true });
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const pages = await (await fetch(`${CDP}/json/list`)).json();
const page = pages.find((p) => p.type === 'page' && p.url === 'about:blank') || pages.find((p) => p.type === 'page');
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
  } else events.push(msg);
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
  if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'eval failed');
  return result.result?.value;
}
async function waitFor(selector, timeout = 15000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    if (await evaluate(`!!document.querySelector(${JSON.stringify(selector)})`)) return;
    await sleep(150);
  }
  throw new Error(`Timed out waiting for ${selector}`);
}
async function waitForText(text, timeout = 15000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    if (await evaluate(`document.body.innerText.includes(${JSON.stringify(text)})`)) return;
    await sleep(150);
  }
  throw new Error(`Timed out waiting for text: ${text}`);
}
async function screenshot(name) {
  const result = await send('Page.captureScreenshot', { format: 'png' });
  fs.writeFileSync(path.join(shots, name), Buffer.from(result.data, 'base64'));
  console.log('screenshot', name);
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
  await sleep(1300);
}

await send('Page.enable');
await send('Runtime.enable');
await send('Log.enable');
await send('Network.enable');
await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1000, deviceScaleFactor: 1, mobile: false });

await login('recruiter@demo.local');

// Talent pool
await send('Page.navigate', { url: `${BASE}/talent` });
await sleep(600);
await waitForText('人才库');
await screenshot('40-talent-pool.png');

// Offers
await send('Page.navigate', { url: `${BASE}/offers` });
await sleep(600);
await waitForText('Offer');
await screenshot('41-offers.png');

// Interview proposals
await send('Page.navigate', { url: `${BASE}/interview-proposals` });
await sleep(600);
await waitForText('面试安排');
await screenshot('42-interview-scheduling.png');

// Billing
await send('Page.navigate', { url: `${BASE}/billing` });
await sleep(600);
await waitForText('账单与用量');
await screenshot('43-billing.png');

// Settings (admin only; recruiter should be denied)
await send('Page.navigate', { url: `${BASE}/settings` });
await sleep(700);
const recruiterSettings = await evaluate("document.body.innerText.includes('没有权限')");
console.log('recruiter settings denied', recruiterSettings);

// Admin settings view
await login('admin@demo.local');
await send('Page.navigate', { url: `${BASE}/settings` });
await sleep(700);
await waitForText('企业设置');
await screenshot('44-settings.png');

// Job sourcing from tenant talent pool
await send('Page.navigate', { url: `${BASE}/jobs` });
await sleep(600);
await waitForText('职位列表');
await evaluate("document.querySelector('a[href^=\"/jobs/\"][data-link]').click(); true");
await sleep(800);
await waitForText('候选人流程');
await waitFor('#ai-source-btn');
await evaluate("document.querySelector('#ai-source-btn').click(); true");
await sleep(1200);
const sourcingText = await evaluate("document.body.innerText.includes('Sourcing Agent')");
console.log('sourcing result visible', sourcingText);
await screenshot('45-job-detail.png');

// Platform billing
await login('platform@interviewos.local');
await send('Page.navigate', { url: `${BASE}/platform/billing` });
await sleep(700);
await waitForText('账单与收款');
await screenshot('46-platform-billing.png');

// Interviewer denied
await login('interviewer@demo.local');
await send('Page.navigate', { url: `${BASE}/settings` });
await sleep(700);
const settingsResult = await evaluate("document.body.innerText.includes('没有权限') || document.body.innerText.includes('FORBIDDEN')");
console.log('interviewer settings correctly denied', settingsResult);
const interviewerNav = await evaluate("({ settings: !!document.querySelector('a[href=\"/settings\"]'), talent: !!document.querySelector('a[href=\"/talent\"]'), offers: !!document.querySelector('a[href=\"/offers\"]') })");
console.log('interviewer nav', JSON.stringify(interviewerNav));

const issues = events.filter((e) => e.method === 'Runtime.exceptionThrown' || (e.method === 'Log.entryAdded' && ['error', 'warning'].includes(e.params.entry.level)));
console.log('console/runtime issues', issues.length);
for (const issue of issues.slice(0, 6)) console.log(JSON.stringify(issue.params));
ws.close();
setTimeout(() => process.exit(issues.length ? 1 : 0), 150);
