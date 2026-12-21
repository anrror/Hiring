import fs from 'node:fs';
import path from 'node:path';
const BASE = process.env.BASE_URL || 'http://127.0.0.1:3000';
const shots = path.resolve('data/screenshots');
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const pages = await (await fetch('http://127.0.0.1:9222/json/list')).json();
const page = pages.find((p) => p.type === 'page' && p.url === 'about:blank') || pages.find((p) => p.type === 'page');
const ws = new WebSocket(page.webSocketDebuggerUrl);
let seq = 0;
const pending = new Map();
const events = [];
ws.addEventListener('message', (event) => {
  const msg = JSON.parse(event.data);
  if (msg.id) {
    const r = pending.get(msg.id);
    if (r) { pending.delete(msg.id); msg.error ? r.reject(new Error(JSON.stringify(msg.error))) : r.resolve(msg.result); }
  } else events.push(msg);
});
await new Promise((resolve, reject) => { ws.addEventListener('open', resolve, { once: true }); ws.addEventListener('error', reject, { once: true }); });
const send = (method, params = {}) => new Promise((resolve, reject) => { const id = ++seq; pending.set(id, { resolve, reject }); ws.send(JSON.stringify({ id, method, params })); });
const evaluate = async (expression) => { const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture: true }); if (r.exceptionDetails) throw new Error(r.exceptionDetails.text); return r.result?.value; };
async function waitFor(selector, timeout = 10000) { const start = Date.now(); while (Date.now() - start < timeout) { if (await evaluate(`!!document.querySelector(${JSON.stringify(selector)})`)) return; await sleep(150); } throw new Error(`timeout ${selector}`); }
async function waitUrl(part, timeout = 10000) { const start = Date.now(); while (Date.now() - start < timeout) { if ((await evaluate('location.href')).includes(part)) return; await sleep(150); } throw new Error(`timeout url ${part}`); }
async function setValue(selector, value) { await evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; el.value = ${JSON.stringify(value)}; el.dispatchEvent(new Event('input', { bubbles: true })); return true; })()`); }
async function shot(name) { const r = await send('Page.captureScreenshot', { format: 'png' }); fs.writeFileSync(path.join(shots, name), Buffer.from(r.data, 'base64')); console.log('screenshot', name); }
await send('Page.enable'); await send('Runtime.enable'); await send('Log.enable'); await send('Network.enable'); await send('Network.clearBrowserCookies');
await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1000, deviceScaleFactor: 1, mobile: false });
await send('Page.navigate', { url: `${BASE}/login` });
await sleep(500); await waitFor('#login-form');
await setValue('#login-email', 'recruiter@demo.local'); await setValue('#login-password', 'DemoPass123!');
await evaluate("document.querySelector('#login-form button[type=\"submit\"]').click()");
await sleep(700); await waitFor('.stat-grid');
await evaluate("document.querySelector('a[href=\"/rubrics\"]').click()");
await sleep(500); await waitFor('.rubric-list');
await shot('17-rubrics-list.png');
const before = await evaluate("document.querySelector('.rubric-row .name')?.innerText", false);
console.log('first rubric before', before);
if (process.env.LIST_ONLY === '1') {
  console.log('list only');
  ws.close(); setTimeout(() => process.exit(0), 100);
} else {
await evaluate("document.querySelector('[data-new-version]').click()");
await sleep(400); await waitFor('#rubric-form');
await shot('18-rubric-version-modal.png');
await evaluate("document.querySelector('#rubric-form button[type=\"submit\"]').click()");
await waitUrl('/rubrics/', 10000);
await sleep(500); await waitFor('.rubric-detail-comp');
await shot('19-rubric-version-created.png');
const title = await evaluate('document.querySelector(".page-head h1")?.innerText');
const version = await evaluate('document.querySelector(".eyebrow")?.innerText');
console.log('new rubric', title, version);
const issues = events.filter((e) => e.method === 'Runtime.exceptionThrown' || e.method === 'Log.entryAdded');
console.log('console/runtime issues', issues.length);
for (const issue of issues.slice(0, 5)) console.log(JSON.stringify(issue.params));
}
ws.close(); setTimeout(() => process.exit(0), 100);
