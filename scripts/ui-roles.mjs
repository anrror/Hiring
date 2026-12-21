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
  if (result.exceptionDetails) throw new Error(result.exceptionDetails.text || 'evaluation failed');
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
async function click(selector) {
  const ok = await evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; el.click(); return true; })()`);
  if (!ok) throw new Error(`Cannot click ${selector}`);
}
async function setValue(selector, value) {
  const ok = await evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; el.value = ${JSON.stringify(value)}; el.dispatchEvent(new Event('input', { bubbles: true })); return true; })()`);
  if (!ok) throw new Error(`Cannot set ${selector}`);
}
async function login(email) {
  await send('Network.clearBrowserCookies');
  await send('Page.navigate', { url: `${BASE}/login` });
  await sleep(500);
  await waitFor('#login-form');
  await setValue('#login-email', email);
  await setValue('#login-password', 'DemoPass123!');
  await click('#login-form button[type="submit"]');
  await sleep(900);
}
async function logout() {
  await evaluate("window.confirm = () => true;");
  await click('[data-logout]');
  await waitFor('#login-form');
}

await send('Page.enable');
await send('Runtime.enable');
await send('Log.enable');
await send('Network.enable');
await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1000, deviceScaleFactor: 1, mobile: false });

// Recruiter creates a session via the API in the page, then a candidate refuses.
await login('recruiter@demo.local');
await waitFor('.stat-grid');
const created = await evaluate(`fetch('/api/sessions', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ candidate_name: '拒绝UI候选人', job_title: '门店运营主管', mode: 'onsite', rubric_id: 'rubric-a-general' }) }).then(r => r.json()).then(s => ({ id: s.id, link: s.candidate_link }))`);
await send('Page.navigate', { url: created.link });
await sleep(500);
await waitFor('#consent-refuse');
await evaluate("window.confirm = () => true;");
await click('#consent-refuse');
await waitForText('你已拒绝采集', 8000);
await screenshot('11-candidate-refused.png');
await send('Page.navigate', { url: `${BASE}/sessions/${created.id}` });
await sleep(500);
await waitFor('.detail-head');
await waitForText('手动模式', 8000);
await screenshot('12-session-manual.png');

// Observer must not see edit controls.
await logout();
await login('observer@demo.local');
await waitFor('.stat-grid');
await send('Page.navigate', { url: `${BASE}/sessions/${created.id}` });
await sleep(500);
await waitFor('.detail-head');
const observerControls = await evaluate(`({ create: !!document.querySelector('#new-session'), upload: !!document.querySelector('#upload-transcribe'), save: !!document.querySelector('[data-save-item]'), submit: !!document.querySelector('#submit-evaluation') })`);
console.log('observer controls', JSON.stringify(observerControls));
await screenshot('13-observer-readonly.png');

// Auditor only gets the audit page.
await logout();
await login('auditor@demo.local');
await waitFor('.audit-list');
const auditorUrl = await evaluate('location.pathname');
console.log('auditor url', auditorUrl);
await screenshot('14-auditor.png');

const issues = events.filter((e) => e.method === 'Runtime.exceptionThrown' || e.method === 'Log.entryAdded');
console.log('console/runtime issues', issues.length);
for (const issue of issues.slice(0, 5)) console.log(JSON.stringify(issue.params));
ws.close();
setTimeout(() => process.exit(0), 100);
