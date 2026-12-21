import fs from 'node:fs';
import path from 'node:path';
const BASE = process.env.BASE_URL || 'http://127.0.0.1:3001';
const MODE = process.env.MODE || 'view';
const SESSION_ID = process.env.FAILURE_SESSION_ID;
const shots = path.resolve('data/screenshots');
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
if (!SESSION_ID) throw new Error('FAILURE_SESSION_ID is required');
const pages = await (await fetch('http://127.0.0.1:9222/json/list')).json();
const page = pages.find((p) => p.type === 'page' && p.url === 'about:blank') || pages.find((p) => p.type === 'page');
const ws = new WebSocket(page.webSocketDebuggerUrl);
let seq = 0;
const pending = new Map();
ws.addEventListener('message', (event) => {
  const msg = JSON.parse(event.data);
  if (msg.id) {
    const r = pending.get(msg.id);
    if (r) { pending.delete(msg.id); msg.error ? r.reject(new Error(JSON.stringify(msg.error))) : r.resolve(msg.result); }
  }
});
await new Promise((resolve, reject) => { ws.addEventListener('open', resolve, { once: true }); ws.addEventListener('error', reject, { once: true }); });
const send = (method, params = {}) => new Promise((resolve, reject) => { const id = ++seq; pending.set(id, { resolve, reject }); ws.send(JSON.stringify({ id, method, params })); });
const evaluate = async (expression) => { const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture: true }); if (r.exceptionDetails) throw new Error(r.exceptionDetails.text); return r.result?.value; };
async function waitFor(selector, timeout = 10000) { const start = Date.now(); while (Date.now() - start < timeout) { if (await evaluate(`!!document.querySelector(${JSON.stringify(selector)})`)) return; await sleep(150); } throw new Error(`timeout ${selector}`); }
async function waitText(text, timeout = 10000) { const start = Date.now(); while (Date.now() - start < timeout) { if (await evaluate(`document.body.innerText.includes(${JSON.stringify(text)})`)) return; await sleep(150); } throw new Error(`timeout text ${text}`); }
async function shot(name) { const r = await send('Page.captureScreenshot', { format: 'png' }); fs.writeFileSync(path.join(shots, name), Buffer.from(r.data, 'base64')); console.log('screenshot', name); }
await send('Page.enable'); await send('Runtime.enable'); await send('Network.enable'); await send('Network.clearBrowserCookies');
await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1000, deviceScaleFactor: 1, mobile: false });
await send('Page.navigate', { url: `${BASE}/login` });
await sleep(500); await waitFor('#login-form');
await evaluate(`(() => { const e = document.querySelector('#login-email'); const p = document.querySelector('#login-password'); e.value = 'recruiter@demo.local'; p.value = 'DemoPass123!'; document.querySelector('#login-form button[type="submit"]').click(); })()`);
await sleep(800); await waitFor('.stat-grid');
await send('Page.navigate', { url: `${BASE}/sessions/${SESSION_ID}` });
await sleep(600); await waitFor('.detail-head');
if (MODE === 'view') {
  await sleep(300);
  await waitText('处理失败');
  const hasRetry = await evaluate("!!document.querySelector('#retry-transcribe')");
  const status = await evaluate("document.querySelector('.detail-head')?.innerText");
  console.log('failure state', status);
  console.log('has retry', hasRetry);
  await evaluate("document.querySelector('.banner')?.scrollIntoView({ block: 'center' });");
  await shot('20-failure-transcribe.png');
} else {
  await waitFor('#retry-transcribe');
  await evaluate("document.querySelector('#retry-transcribe').click()");
  await sleep(1000);
  await waitFor('.transcript', 10000);
  const status = await evaluate("document.querySelector('.detail-head')?.innerText");
  console.log('retry state', status);
  await shot('21-failure-retry-success.png');
}
ws.close(); setTimeout(() => process.exit(0), 100);
