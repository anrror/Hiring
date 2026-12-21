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
async function waitFor(selector, timeout = 8000) { const start = Date.now(); while (Date.now() - start < timeout) { if (await evaluate(`!!document.querySelector(${JSON.stringify(selector)})`)) return; await sleep(150); } throw new Error(`timeout ${selector}`); }
async function setValue(selector, value) { await evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); el.value = ${JSON.stringify(value)}; el.dispatchEvent(new Event('input', { bubbles: true })); })()`); }
async function shot(name) { const r = await send('Page.captureScreenshot', { format: 'png' }); fs.writeFileSync(path.join(shots, name), Buffer.from(r.data, 'base64')); console.log('screenshot', name); }
await send('Page.enable'); await send('Runtime.enable'); await send('Network.enable'); await send('Network.clearBrowserCookies');
await send('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 2, mobile: true });
await send('Page.navigate', { url: `${BASE}/login` });
await sleep(600); await waitFor('#login-form');
await shot('15-mobile-login.png');
await setValue('#login-email', 'recruiter@demo.local'); await setValue('#login-password', 'DemoPass123!');
await evaluate("document.querySelector('#login-form button[type=\"submit\"]').click()");
await sleep(900); await waitFor('.stat-grid');
await shot('16-mobile-dashboard.png');
console.log('overflow', await evaluate('({inner: innerWidth, scroll: document.documentElement.scrollWidth})'));
ws.close(); setTimeout(() => process.exit(0), 100);
