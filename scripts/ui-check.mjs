import fs from 'node:fs';
import path from 'node:path';

const CDP = 'http://127.0.0.1:9222';
const BASE = process.env.BASE_URL || 'http://127.0.0.1:3000';
const shots = path.resolve('data/screenshots');
fs.mkdirSync(shots, { recursive: true });

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function getPage() {
  const pages = await (await fetch(`${CDP}/json/list`)).json();
  const page = pages.find((p) => p.type === 'page' && p.url === 'about:blank') || pages.find((p) => p.type === 'page');
  if (!page) throw new Error('No CDP page available');
  return page;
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
      if (msg.error) resolver.reject(new Error(JSON.stringify(msg.error)));
      else resolver.resolve(msg.result);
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

async function evaluate(expression, awaitPromise = true) {
  const result = await send('Runtime.evaluate', {
    expression,
    awaitPromise,
    returnByValue: true,
    userGesture: true,
  });
  if (result.exceptionDetails) {
    throw new Error(result.exceptionDetails.text || 'JS evaluation failed');
  }
  return result.result?.value;
}

async function waitFor(selector, timeout = 12000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    const found = await evaluate(`!!document.querySelector(${JSON.stringify(selector)})`, false).catch(() => false);
    if (found) return true;
    await sleep(150);
  }
  throw new Error(`Timed out waiting for ${selector}`);
}

async function waitForUrl(part, timeout = 12000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    const url = await evaluate('location.href', false).catch(() => '');
    if (url.includes(part)) return url;
    await sleep(150);
  }
  throw new Error(`Timed out waiting for URL containing ${part}`);
}

async function waitForText(text, timeout = 12000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    const found = await evaluate(`document.body.innerText.includes(${JSON.stringify(text)})`, false).catch(() => false);
    if (found) return true;
    await sleep(150);
  }
  throw new Error(`Timed out waiting for text: ${text}`);
}

async function screenshot(name) {
  const result = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
  const file = path.join(shots, name);
  fs.writeFileSync(file, Buffer.from(result.data, 'base64'));
  console.log('screenshot', file);
}

async function click(selector) {
  const ok = await evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; el.click(); return true; })()`);
  if (!ok) throw new Error(`Cannot click ${selector}`);
}

async function setValue(selector, value) {
  const ok = await evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; el.value = ${JSON.stringify(value)}; el.dispatchEvent(new Event('input', { bubbles: true })); el.dispatchEvent(new Event('change', { bubbles: true })); return true; })()`);
  if (!ok) throw new Error(`Cannot set ${selector}`);
}

await send('Page.enable');
await send('Runtime.enable');
await send('Log.enable');
await send('Network.enable');
await send('Network.clearBrowserCookies');
await send('Emulation.setDeviceMetricsOverride', {
  width: 1440,
  height: 1000,
  deviceScaleFactor: 1,
  mobile: false,
});

await send('Page.navigate', { url: `${BASE}/login` });
await sleep(1200);
await waitFor('#login-form');
await screenshot('01-login.png');

await setValue('#login-email', 'recruiter@demo.local');
await setValue('#login-password', 'DemoPass123!');
await click('#login-form button[type="submit"]');
await waitFor('.stat-grid', 12000);
await sleep(500);
await screenshot('02-dashboard.png');

await click('#new-session');
await waitFor('#new-session-form');
await setValue('#ns-candidate', '浏览器测试候选人');
await setValue('#ns-email', 'browser@example.com');
await setValue('#ns-job', '高级后端工程师');
await setValue('#ns-title', '浏览器端到端验证');
await screenshot('03-new-session-modal.png');
await click('#new-session-form button[type="submit"]');
await waitForUrl('/sessions/', 12000);
const sessionUrl = await evaluate('location.href', false);
await waitFor('.consent-panel');
await sleep(400);
await screenshot('04-session-detail-awaiting.png');
const consentLink = await evaluate("document.querySelector('.link-box code')?.textContent?.trim() || ''", false);
if (!consentLink) throw new Error('No candidate consent link found');

await send('Page.navigate', { url: consentLink });
await sleep(900);
await waitFor('#consent-grant');
const prechecked = await evaluate("document.querySelectorAll('[data-scope]:checked').length", false);
const grantDisabled = await evaluate("document.getElementById('consent-grant')?.disabled", false);
console.log('prechecked scopes', prechecked, 'grant disabled initially', grantDisabled);
if (prechecked !== 0) throw new Error('Consent checkboxes must not be pre-checked');
if (!grantDisabled) throw new Error('Grant button must be disabled until the candidate actively selects record');
await screenshot('05-candidate-consent.png');
// Affirmative, non-prechecked consent: the candidate must actively choose each scope.
await evaluate("document.querySelector('[data-scope=record]').click(); document.querySelector('[data-scope=transcribe]').click(); document.querySelector('[data-scope=ai_evaluate]').click();", false);
await click('#consent-grant');
await sleep(900);
await waitFor('.consent-status');
await screenshot('06-candidate-consented.png');

await send('Page.navigate', { url: sessionUrl });
await sleep(500);
await waitFor('#demo-transcribe');
await click('#demo-transcribe');
await waitFor('#generate-evaluation', 12000);
await sleep(300);
await screenshot('07-transcript-ready.png');

await click('#generate-evaluation');
await waitFor('.item-card', 12000);
await sleep(400);
await evaluate("document.querySelector('.item-card')?.scrollIntoView({ block: 'start' });", false);
await sleep(300);
await screenshot('08-evaluation-review.png');

let rounds = 0;
while (rounds < 10) {
  const pendingCount = await evaluate("document.querySelectorAll('.item-card .review-state.pending').length", false);
  if (!pendingCount) break;
  await evaluate("(() => { const card = document.querySelector('.item-card .review-state.pending')?.closest('.item-card'); if (!card) return false; const cb = card.querySelector('[data-reviewed]'); if (cb) cb.checked = true; const btn = card.querySelector('[data-save-item]'); if (!btn) return false; btn.click(); return true; })();");
  await sleep(900);
  rounds += 1;
}
if (rounds >= 10) throw new Error('Review loop did not converge');
await waitFor('#submit-evaluation');
await evaluate("document.querySelector('#submit-evaluation')?.scrollIntoView({ block: 'center' });", false);
await sleep(300);
await screenshot('09-evaluation-reviewed.png');
await evaluate('window.confirm = () => true;', false);
await click('#submit-evaluation');
await sleep(800);
await waitForText('人工已提交', 8000);
await evaluate("document.querySelector('.eval-summary')?.scrollIntoView({ block: 'start' });", false);
await sleep(300);
await screenshot('10-submitted.png');

const errors = events.filter((e) => e.method === 'Runtime.exceptionThrown' || e.method === 'Log.entryAdded').map((e) => e.params);
console.log('console/runtime issues', errors.length);
for (const error of errors.slice(0, 10)) console.log(JSON.stringify(error));
console.log('final url', await evaluate('location.href', false));
console.log('final status text', await evaluate("document.querySelector('.detail-head')?.innerText", false));
ws.close();
setTimeout(() => process.exit(0), 100);
