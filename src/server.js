import http from 'node:http';
import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { pathToFileURL } from 'node:url';
import { getConfig, describeExternalConfig } from './config.js';
import { createDb } from './db.js';
import { randomToken } from './security.js';
import {
  HttpError,
  SCOPES,
  applyConsent,
  createRubric,
  createRubricVersion,
  createSession,
  demoTranscribeSession,
  evaluateSession,
  exportSession,
  getConfigInfo,
  getDashboard,
  getEvaluation,
  getPublicConsent,
  getRubric,
  getSessionDetail,
  getSessionForUser,
  getUserByToken,
  listAudit,
  listRubrics,
  listSessions,
  listUsers,
  login,
  logout,
  manualComplete,
  publicUser,
  rotateConsentLink,
  storeAudio,
  submitEvaluation,
  transcribeSession,
  updateEvaluationItem,
  addObserver,
  listObservers,
  removeObserver,
  exportAudit,
  listPlatformAudit,
} from './services.js';
import {
  UsageError,
  listPlans,
  platformOverview,
  platformTenantDetail,
  subscriptionUsage,
  tenantUsageForUser,
  updateSubscription,
} from './usage.js';
import {
  connectChannel,
  createApplication,
  createJob,
  getJob,
  listApplications,
  listChannels,
  listJobs,
  publishJob,
  recruitingOverview,
  updateApplication,
  updateJob,
} from './recruiting.js';
import { syncAtsJobs, importAtsCandidates } from './atsConnectors.js';
import {
  BillingError,
  billingSummary,
  createCurrentInvoice,
  getTenantSettings,
  listInvoices,
  markInvoicePaid,
  platformRevenue,
  updateTenantSettings,
} from './credits.js';
import {
  authenticateApiKey,
  beginMfaEnrollment,
  confirmMfaEnrollment,
  createApiKey,
  disableMfa,
  getSsoStatus,
  listApiKeys,
  mfaStatus,
  revokeApiKey,
  updateSsoConfig,
} from './authExtras.js';
import { createTalent, listTalent, runSourcing } from './sourcing.js';
import {
  authorizeOidc,
  authenticateScim,
  buildInterviewInvite,
  confirmPayment,
  createOidcClient,
  createPaymentIntent,
  ensureScimToken,
  exchangeOidcCode,
  issueOidcCode,
  listNotifications,
  listOidcClients,
  listPaymentsAndLedger,
  markNotificationSent,
  oidcJwks,
  publicJob,
  publicJobApply,
  queueNotification,
  refundPayment,
  rotateScimToken,
  scimCreateUser,
  scimListUsers,
} from './selfHosted.js';
import {
  confirmInterviewProposal,
  createOffer,
  getOffer,
  listInterviewProposals,
  listOffers,
  proposeInterview,
  transitionOffer,
  updateOffer,
} from './offers.js';
import {
  approveJobIntake,
  createHiringMemory,
  hiringCopilot,
  listAgentRuns,
  listHiringMemory,
  runCandidateBrief,
  runJobIntake,
  screenApplication,
  updateHiringMemory,
} from './ai.js';

const PUBLIC_DIR = path.resolve(process.cwd(), 'public');

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
};

function securityHeaders(res) {
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.setHeader('X-Frame-Options', 'DENY');
  res.setHeader('Referrer-Policy', 'no-referrer');
  res.setHeader('Permissions-Policy', 'camera=(), microphone=(self)');
  res.setHeader(
    'Content-Security-Policy',
    "default-src 'self'; img-src 'self' data:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'",
  );
}

function send(res, status, body, headers = {}) {
  res.writeHead(status, { 'Cache-Control': 'no-store', ...headers });
  res.end(body);
}

function json(res, status, data, headers = {}) {
  send(res, status, JSON.stringify(data), {
    'Content-Type': 'application/json; charset=utf-8',
    ...headers,
  });
}

function parseCookies(header) {
  const result = {};
  for (const part of String(header || '').split(';')) {
    const idx = part.indexOf('=');
    if (idx === -1) continue;
    const key = part.slice(0, idx).trim();
    const value = part.slice(idx + 1).trim();
    result[key] = decodeURIComponent(value);
  }
  return result;
}

function setCookie(res, name, value, maxAgeSeconds, secure) {
  const parts = [
    `${name}=${encodeURIComponent(value)}`,
    'Path=/',
    'HttpOnly',
    'SameSite=Lax',
    `Max-Age=${maxAgeSeconds}`,
  ];
  if (secure) parts.push('Secure');
  res.setHeader('Set-Cookie', parts.join('; '));
}

function clearCookie(res, secure) {
  const parts = ['ios_session=', 'Path=/', 'HttpOnly', 'SameSite=Lax', 'Max-Age=0'];
  if (secure) parts.push('Secure');
  res.setHeader('Set-Cookie', parts.join('; '));
}

async function readJson(req, limit = 1_000_000) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > limit) throw new HttpError(413, 'BODY_TOO_LARGE', '请求体过大。');
    chunks.push(chunk);
  }
  if (!size) return {};
  try {
    return JSON.parse(Buffer.concat(chunks).toString('utf8'));
  } catch {
    throw new HttpError(400, 'BAD_JSON', '请求体不是有效 JSON。');
  }
}

async function readAudioToTemp(req, config) {
  fs.mkdirSync(path.join(config.dataDir, 'tmp'), { recursive: true });
  const tempPath = path.join(config.dataDir, 'tmp', `${randomToken(12)}.upload`);
  const out = fs.createWriteStream(tempPath);
  const hash = crypto.createHash('sha256');
  let size = 0;
  const limit = config.maxAudioMb * 1024 * 1024;
  try {
    for await (const chunk of req) {
      size += chunk.length;
      if (size > limit) throw new HttpError(413, 'AUDIO_TOO_LARGE', `音频不能超过 ${config.maxAudioMb} MB。`);
      hash.update(chunk);
      if (!out.write(chunk)) await new Promise((resolve) => out.once('drain', resolve));
    }
    await new Promise((resolve) => out.end(resolve));
    return { tempPath, size, sha256: hash.digest('hex') };
  } catch (error) {
    out.destroy();
    try {
      fs.unlinkSync(tempPath);
    } catch {
      // ignore cleanup error
    }
    throw error;
  }
}

function authUser(req, db) {
  const authorization = String(req.headers.authorization || '');
  if (authorization.toLowerCase().startsWith('bearer ')) {
    return authenticateApiKey(db, authorization.slice(7).trim());
  }
  const cookies = parseCookies(req.headers.cookie);
  return getUserByToken(db, cookies.ios_session || '');
}

function requireApiScope(user, method, pathname) {
  if (!user?.api_key_id) return;
  const scopes = user.scopes || [];
  const read = method === 'GET';
  const needed = pathname.startsWith('/api/jobs')
    ? read ? 'jobs:read' : 'jobs:write'
    : pathname.startsWith('/api/applications')
      ? read ? 'applications:read' : 'applications:write'
      : pathname.startsWith('/api/offers')
        ? read ? 'offers:read' : 'offers:write'
        : pathname.startsWith('/api/audit')
          ? 'audit:read'
          : null;
  if (needed && !scopes.includes(needed)) {
    throw new HttpError(403, 'API_SCOPE_REQUIRED', `API Key 缺少 ${needed} 权限。`);
  }
  if (!needed) {
    throw new HttpError(403, 'API_KEY_PATH_FORBIDDEN', 'API Key 只能访问受支持的业务接口。');
  }
}

function requireUser(req, db) {
  const user = authUser(req, db);
  if (!user) throw new HttpError(401, 'UNAUTHENTICATED', '请先登录。');
  return user;
}

function routeMatch(pathname, pattern) {
  const match = pathname.match(pattern);
  return match
    ? match.slice(1).map((part) => (part === undefined ? undefined : decodeURIComponent(part)))
    : null;
}

async function serveStatic(req, res, pathname) {
  let relative = pathname === '/' ? '/index.html' : pathname;
  if (relative.startsWith('/sessions/') || relative.startsWith('/consent/') || relative === '/login' || relative === '/audit') {
    relative = '/index.html';
  }
  const full = path.resolve(PUBLIC_DIR, `.${relative}`);
  if (!full.startsWith(PUBLIC_DIR)) {
    send(res, 403, 'Forbidden');
    return;
  }
  if (!fs.existsSync(full) || !fs.statSync(full).isFile()) {
    if (!path.extname(relative)) {
      const index = path.join(PUBLIC_DIR, 'index.html');
      send(res, 200, fs.readFileSync(index), { 'Content-Type': MIME['.html'] });
      return;
    }
    send(res, 404, 'Not found');
    return;
  }
  const ext = path.extname(full).toLowerCase();
  const headers = {
    'Content-Type': MIME[ext] || 'application/octet-stream',
    'Cache-Control': ext === '.html' ? 'no-store' : 'no-cache',
  };
  send(res, 200, fs.readFileSync(full), headers);
}

function streamAudio(req, res, db, user, sessionId) {
  const session = getSessionForUser(db, user, sessionId);
  const asset = db
    .prepare('SELECT * FROM audio_assets WHERE session_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 1')
    .get(session.id);
  if (!asset || !fs.existsSync(asset.path)) {
    throw new HttpError(404, 'AUDIO_NOT_FOUND', '没有可用音频。');
  }
  const stat = fs.statSync(asset.path);
  const range = req.headers.range;
  const common = {
    'Content-Type': asset.mime || 'application/octet-stream',
    'Accept-Ranges': 'bytes',
    'Cache-Control': 'no-store',
  };
  if (range) {
    const m = /^bytes=(\d*)-(\d*)$/.exec(range);
    if (!m) throw new HttpError(416, 'BAD_RANGE', 'Range 请求不合法。');
    const start = m[1] ? Number(m[1]) : 0;
    const end = m[2] ? Math.min(Number(m[2]), stat.size - 1) : stat.size - 1;
    if (start > end || start >= stat.size) throw new HttpError(416, 'BAD_RANGE', 'Range 超出文件范围。');
    res.writeHead(206, {
      ...common,
      'Content-Range': `bytes ${start}-${end}/${stat.size}`,
      'Content-Length': String(end - start + 1),
    });
    fs.createReadStream(asset.path, { start, end }).pipe(res);
    return;
  }
  res.writeHead(200, { ...common, 'Content-Length': String(stat.size) });
  fs.createReadStream(asset.path).pipe(res);
}

async function handleApi(req, res, pathname, searchParams, db, config) {
  const method = req.method || 'GET';
  if (method === 'GET' && pathname === '/api/health') {
    return json(res, 200, {
      ok: true,
      app: config.appName,
      external: describeExternalConfig(config),
      demoEndpoints: config.enableDemoEndpoints,
    });
  }
  if (method === 'GET' && pathname === '/api/config') {
    return json(res, 200, getConfigInfo(config));
  }
  if (method === 'POST' && pathname === '/api/auth/login') {
    const body = await readJson(req);
    const result = login(db, config, body);
    const maxAge = Math.max(1, Math.round(config.sessionTtlHours * 3600));
    setCookie(res, 'ios_session', result.token, maxAge, config.secureCookies);
    return json(res, 200, { user: result.user, expiresAt: result.expiresAt });
  }
  if (method === 'POST' && pathname === '/api/auth/mfa/begin') {
    const user = requireUser(req, db);
    return json(res, 200, beginMfaEnrollment(db, user));
  }
  if (method === 'POST' && pathname === '/api/auth/mfa/confirm') {
    const user = requireUser(req, db);
    const body = await readJson(req);
    return json(res, 200, confirmMfaEnrollment(db, user, body.code));
  }
  if (method === 'POST' && pathname === '/api/auth/mfa/disable') {
    const user = requireUser(req, db);
    return json(res, 200, disableMfa(db, user));
  }
  if (method === 'GET' && pathname === '/api/auth/mfa') {
    const user = requireUser(req, db);
    return json(res, 200, mfaStatus(db, user));
  }
  if (method === 'POST' && pathname === '/api/auth/logout') {
    const cookies = parseCookies(req.headers.cookie);
    logout(db, cookies.ios_session || '');
    clearCookie(res, config.secureCookies);
    return json(res, 200, { ok: true });
  }
  if (method === 'GET' && pathname === '/api/auth/session') {
    const user = authUser(req, db);
    return json(res, 200, { user: user ? publicUser(user) : null });
  }
  if (method === 'GET' && pathname === '/api/me') {
    const user = requireUser(req, db);
    return json(res, 200, { user: publicUser(user) });
  }
  // ---- Public careers page (application intake; no auth required) ----
  if (method === 'GET' && pathname === '/api/public/careers') {
    const tenants = db.prepare("SELECT id, name, slug FROM tenants WHERE kind = 'customer' AND status = 'active' ORDER BY name").all();
    const jobs = db.prepare("SELECT j.id, j.tenant_id, j.title, j.dept, j.location, t.name AS tenant_name, t.slug FROM jobs j JOIN tenants t ON t.id = j.tenant_id WHERE j.status = 'recruiting' AND t.kind = 'customer' ORDER BY j.created_at DESC").all();
    return json(res, 200, { tenants, jobs });
  }
  const publicJobView = routeMatch(pathname, /^\/api\/public\/careers\/([^/]+)\/jobs\/([^/]+)$/);
  if (publicJobView && method === 'GET') {
    return json(res, 200, publicJob(db, publicJobView[0], publicJobView[1]));
  }
  const publicJobSubmit = routeMatch(pathname, /^\/api\/public\/careers\/([^/]+)\/jobs\/([^/]+)\/apply$/);
  if (publicJobSubmit && method === 'POST') {
    const body = await readJson(req);
    body.ip = req.socket.remoteAddress || null;
    body.userAgent = String(req.headers['user-agent'] || '').slice(0, 300);
    return json(res, 201, publicJobApply(db, publicJobSubmit[0], publicJobSubmit[1], body));
  }
  // ---- Self-hosted OIDC endpoints ----
  if (method === 'GET' && pathname === '/api/oidc/.well-known/openid-configuration') {
    return json(res, 200, {
      issuer: config.publicBaseUrl,
      authorization_endpoint: `${config.publicBaseUrl}/api/oidc/authorize`,
      token_endpoint: `${config.publicBaseUrl}/api/oidc/token`,
      jwks_uri: `${config.publicBaseUrl}/api/oidc/jwks`,
      response_types_supported: ['code'],
      subject_types_supported: ['public'],
      id_token_signing_alg_values_supported: ['HS256'],
      scopes_supported: ['openid', 'profile', 'email'],
      grant_types_supported: ['authorization_code'],
    });
  }
  if (method === 'GET' && pathname === '/api/oidc/jwks') return json(res, 200, oidcJwks());
  if (method === 'GET' && pathname === '/api/oidc/authorize') {
    const params = Object.fromEntries(searchParams.entries());
    const view = authorizeOidc(db, config, params);
    return json(res, 200, { ...view, login_required: true, hint: '先登录，再用当前会话 POST 到本地址提交批准。' });
  }
  if (method === 'POST' && pathname === '/api/oidc/authorize') {
    const user = requireUser(req, db);
    const body = await readJson(req);
    return json(res, 200, issueOidcCode(db, config, user, body));
  }
  if (method === 'POST' && pathname === '/api/oidc/token') {
    const body = await readJson(req);
    return json(res, 200, exchangeOidcCode(db, body));
  }
  // ---- SCIM-like endpoints (token protected; no auth session) ----
  if (pathname.startsWith('/api/scim/v2/')) {
    const authorization = String(req.headers.authorization || '');
    const token = authorization.toLowerCase().startsWith('bearer ') ? authorization.slice(7).trim() : '';
    const scim = authenticateScim(db, token);
    if (!scim) throw new HttpError(401, 'SCIM_UNAUTHORIZED', 'SCIM token 无效。');
    if (method === 'GET' && pathname === '/api/scim/v2/Users') {
      const users = scimListUsers(db, scim.tenant_id);
      return json(res, 200, { schemas: ['urn:ietf:params:scim:api:messages:2.0:ListResponse'], totalResults: users.length, Resources: users });
    }
    if (method === 'POST' && pathname === '/api/scim/v2/Users') {
      const body = await readJson(req);
      return json(res, 201, scimCreateUser(db, scim.tenant_id, body));
    }
    throw new HttpError(404, 'SCIM_NOT_FOUND', 'SCIM 接口不存在。');
  }
  const publicConsent = routeMatch(pathname, /^\/api\/public\/consent\/([^/]+)$/);
  if (publicConsent) {
    const token = publicConsent[0];
    if (method === 'GET') return json(res, 200, getPublicConsent(db, config, token));
    if (method === 'POST') {
      const body = await readJson(req);
      body.ip = req.socket.remoteAddress || null;
      body.userAgent = String(req.headers['user-agent'] || '').slice(0, 300);
      return json(res, 200, applyConsent(db, config, token, body));
    }
    throw new HttpError(405, 'METHOD_NOT_ALLOWED', 'Method not allowed');
  }
  const user = requireUser(req, db);
  if (user.tenant_id === 'tenant-platform') {
    const platformAllowed = ['/api/auth/logout', '/api/auth/mfa', '/api/me', '/api/health', '/api/config', '/api/platform'];
    const ok = platformAllowed.some((prefix) => pathname === prefix || pathname.startsWith(`${prefix}/`));
    void ok;
    if (!ok) throw new HttpError(403, 'PLATFORM_SCOPE', '平台管理员只能访问平台经营/审计/账单接口。');
  }
  if (user.api_key_id) {
    const allowed = [
      ['/api/health', 'GET'],
      ['/api/config', 'GET'],
      ['/api/me', 'GET'],
      ['/api/jobs', 'GET'],
      ['/api/jobs', 'POST'],
      ['/api/applications', 'GET'],
      ['/api/applications', 'POST'],
      ['/api/offers', 'GET'],
      ['/api/offers', 'POST'],
      ['/api/audit', 'GET'],
    ];
    const fine = allowed.some(([prefix, verb]) => verb === method && (pathname === prefix || pathname.startsWith(`${prefix}/`)));
    if (!fine) throw new HttpError(403, 'API_KEY_PATH_FORBIDDEN', 'API Key 只能访问受支持的业务接口。');
    requireApiScope(user, method, pathname);
  }
  if (method === 'GET' && pathname === '/api/dashboard') return json(res, 200, getDashboard(db, user));
  if (method === 'GET' && pathname === '/api/rubrics') return json(res, 200, { rubrics: listRubrics(db, user) });
  if (method === 'POST' && pathname === '/api/rubrics') {
    const body = await readJson(req);
    return json(res, 201, createRubric(db, user, body));
  }
  const rubricAction = routeMatch(pathname, /^\/api\/rubrics\/([^/]+)(?:\/([^/]+))?$/);
  if (rubricAction) {
    const [rubricId, action] = rubricAction;
    if (method === 'GET' && !action) return json(res, 200, getRubric(db, user, rubricId));
    if (method === 'POST' && action === 'versions') {
      const body = await readJson(req);
      return json(res, 201, createRubricVersion(db, user, rubricId, body));
    }
  }
  if (method === 'GET' && pathname === '/api/users') return json(res, 200, { users: listUsers(db, user) });
  if (method === 'GET' && pathname === '/api/usage') {
    return json(res, 200, tenantUsageForUser(db, user));
  }
  if (method === 'GET' && pathname === '/api/ats') {
    return json(res, 200, {
      providers: [
        { id: 'greenhouse', name: 'Greenhouse', configured: Boolean(config.ats?.greenhouse?.clientId && config.ats?.greenhouse?.clientSecret && config.ats?.greenhouse?.userId), candidatesConfigured: Boolean(config.ats?.greenhouse?.clientId && config.ats?.greenhouse?.clientSecret && config.ats?.greenhouse?.userId), required: ['GREENHOUSE_CLIENT_ID', 'GREENHOUSE_CLIENT_SECRET', 'GREENHOUSE_USER_ID'] },
        { id: 'ashby', name: 'Ashby', configured: Boolean(config.ats?.ashby?.apiKey), candidatesConfigured: Boolean(config.ats?.ashby?.apiKey), required: ['ASHBY_API_KEY'] },
        { id: 'moka', name: 'Moka', configured: Boolean(config.ats?.moka?.baseUrl && config.ats?.moka?.apiKey && config.ats?.moka?.jobsPath), candidatesConfigured: Boolean(config.ats?.moka?.baseUrl && config.ats?.moka?.apiKey && config.ats?.moka?.candidatesPath), required: ['MOKA_BASE_URL', 'MOKA_API_KEY', 'MOKA_JOBS_PATH', 'MOKA_CANDIDATES_PATH'] },
      ],
    });
  }
  const atsCandidates = routeMatch(pathname, /^\/api\/ats\/([^/]+)\/candidates\/import$/);
  if (atsCandidates && method === 'POST') {
    return json(res, 200, await importAtsCandidates(db, config, user, atsCandidates[0]));
  }
  const atsAction = routeMatch(pathname, /^\/api\/ats\/([^/]+)\/sync$/);
  if (atsAction && method === 'POST') {
    return json(res, 200, await syncAtsJobs(db, config, user, atsAction[0]));
  }
  if (method === 'GET' && pathname === '/api/hiring/overview') {
    return json(res, 200, recruitingOverview(db, user));
  }
  if (method === 'GET' && pathname === '/api/model-routing') {
    if (!['admin', 'recruiter'].includes(user.role)) throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以查看模型路由。');
    return json(res, 200, {
      provider: config.llm.provider,
      default_model: config.llm.model || null,
      routes: {
        orchestrator: config.models?.orchestrator || config.llm.model || null,
        evidence: config.models?.evidence || config.llm.model || null,
        agents: config.models?.agents || config.llm.model || null,
      },
      note: '模型路由只改变 OpenAI-compatible LLM 的 model id；Mock 下不调用外部。专用模型（ASR/Evidence/Rubric）当前为规则/适配层。',
    });
  }
  if (method === 'GET' && pathname === '/api/jobs') return json(res, 200, { jobs: listJobs(db, user) });
  if (method === 'POST' && pathname === '/api/jobs') {
    const body = await readJson(req);
    return json(res, 201, createJob(db, user, body));
  }
  const jobAction = routeMatch(pathname, /^\/api\/jobs\/([^/]+)(?:\/([^/]+))?$/);
  if (jobAction) {
    const [jobId, action] = jobAction;
    if (method === 'GET' && !action) return json(res, 200, getJob(db, user, jobId));
    if (method === 'PATCH' && !action) {
      const body = await readJson(req);
      return json(res, 200, updateJob(db, user, jobId, body));
    }
    if (method === 'POST' && action === 'publish') {
      const body = await readJson(req);
      return json(res, 201, publishJob(db, user, jobId, body.channel_id));
    }
  }
  if (method === 'GET' && pathname === '/api/channels') return json(res, 200, { channels: listChannels(db, user) });
  const channelAction = routeMatch(pathname, /^\/api\/channels\/([^/]+)\/connect$/);
  if (channelAction && method === 'POST') {
    const body = await readJson(req);
    return json(res, 200, { channels: connectChannel(db, user, channelAction[0], body) });
  }
  if (method === 'GET' && pathname === '/api/applications') {
    return json(res, 200, { applications: listApplications(db, user, { jobId: searchParams.get('job') || undefined }) });
  }
  if (method === 'POST' && pathname === '/api/applications') {
    const body = await readJson(req);
    return json(res, 201, createApplication(db, user, body));
  }
  const applicationAction = routeMatch(pathname, /^\/api\/applications\/([^/]+)(?:\/([^/]+))?$/);
  if (applicationAction) {
    const [applicationId, action] = applicationAction;
    if (action === 'screen' && method === 'POST') {
      return json(res, 200, await screenApplication(db, config, user, applicationId));
    }
    if (method === 'PATCH' && !action) {
      const body = await readJson(req);
      return json(res, 200, updateApplication(db, user, applicationId, body));
    }
  }
  if (method === 'GET' && pathname === '/api/hiring-memory') {
    return json(res, 200, { memory: listHiringMemory(db, user) });
  }
  if (method === 'POST' && pathname === '/api/hiring-memory') {
    const body = await readJson(req);
    return json(res, 201, createHiringMemory(db, user, body));
  }
  const memoryAction = routeMatch(pathname, /^\/api\/hiring-memory\/([^/]+)$/);
  if (memoryAction && method === 'PATCH') {
    const body = await readJson(req);
    return json(res, 200, updateHiringMemory(db, user, memoryAction[0], body));
  }
  if (method === 'GET' && pathname === '/api/agent-runs') {
    return json(res, 200, { runs: listAgentRuns(db, user, { limit: searchParams.get('limit') || 50 }) });
  }
  if (method === 'POST' && pathname === '/api/agents/job-intake') {
    const body = await readJson(req);
    return json(res, 200, await runJobIntake(db, config, user, body));
  }
  const agentApproval = routeMatch(pathname, /^\/api\/agent-runs\/([^/]+)\/approve$/);
  if (agentApproval && method === 'POST') {
    const body = await readJson(req);
    return json(res, 200, approveJobIntake(db, user, agentApproval[0], body));
  }
  if (method === 'POST' && pathname === '/api/copilot') {
    const body = await readJson(req);
    return json(res, 200, hiringCopilot(db, user, body.question));
  }
  // ---- Sourcing / talent pool ----
  if (method === 'GET' && pathname === '/api/talent') {
    return json(res, 200, { talent: listTalent(db, user, { q: searchParams.get('q') || undefined }) });
  }
  if (method === 'POST' && pathname === '/api/talent') {
    const body = await readJson(req);
    return json(res, 201, createTalent(db, user, body));
  }
  const sourcingAction = routeMatch(pathname, /^\/api\/jobs\/([^/]+)\/source$/);
  if (sourcingAction && method === 'POST') {
    return json(res, 200, await runSourcing(db, config, user, sourcingAction[0]));
  }
  // ---- Offers ----
  if (method === 'GET' && pathname === '/api/offers') {
    return json(res, 200, { offers: listOffers(db, user, { jobId: searchParams.get('job') || undefined }) });
  }
  if (method === 'POST' && pathname === '/api/offers') {
    const body = await readJson(req);
    return json(res, 201, createOffer(db, user, body));
  }
  const offerAction = routeMatch(pathname, /^\/api\/offers\/([^/]+)(?:\/([^/]+))?$/);
  if (offerAction) {
    const [offerId, action] = offerAction;
    if (method === 'GET' && !action) return json(res, 200, getOffer(db, user, offerId));
    if (method === 'PATCH' && !action) {
      const body = await readJson(req);
      return json(res, 200, updateOffer(db, user, offerId, body));
    }
    if (method === 'POST' && action) {
      const body = await readJson(req);
      return json(res, 200, transitionOffer(db, user, offerId, action, body));
    }
  }
  // ---- Interview scheduling ----
  if (method === 'GET' && pathname === '/api/interview-proposals') {
    return json(res, 200, { proposals: listInterviewProposals(db, user) });
  }
  if (method === 'POST' && pathname === '/api/interview-proposals') {
    const body = await readJson(req);
    return json(res, 201, proposeInterview(db, user, body));
  }
  const proposalAction = routeMatch(pathname, /^\/api\/interview-proposals\/([^/]+)\/confirm$/);
  if (proposalAction && method === 'POST') {
    return json(res, 200, confirmInterviewProposal(db, config, user, proposalAction[0], createSession));
  }
  // ---- Billing / settings / SSO / API keys ----
  if (method === 'GET' && pathname === '/api/billing') {
    return json(res, 200, billingSummary(db, user));
  }
  if (method === 'GET' && pathname === '/api/settings') {
    if (!['admin'].includes(user.role)) throw new HttpError(403, 'FORBIDDEN', '只有租户管理员可以查看企业设置。');
    return json(res, 200, getTenantSettings(db, user.tenant_id));
  }
  if (method === 'PATCH' && pathname === '/api/settings') {
    const body = await readJson(req);
    return json(res, 200, updateTenantSettings(db, user, body));
  }
  if (method === 'GET' && pathname === '/api/sso') return json(res, 200, getSsoStatus(db, user));
  if (method === 'PATCH' && pathname === '/api/sso') {
    const body = await readJson(req);
    return json(res, 200, updateSsoConfig(db, user, body));
  }
  // Self-hosted notifications (local outbox)
  if (method === 'GET' && pathname === '/api/notifications') {
    return json(res, 200, { notifications: listNotifications(db, user, { limit: searchParams.get('limit') || 100 }) });
  }
  if (method === 'POST' && pathname === '/api/notifications') {
    const body = await readJson(req);
    return json(res, 201, queueNotification(db, user, body));
  }
  const notificationSent = routeMatch(pathname, /^\/api\/notifications\/([^/]+)\/sent$/);
  if (notificationSent && method === 'POST') {
    return json(res, 200, markNotificationSent(db, user, notificationSent[0]));
  }
  const inviteAction = routeMatch(pathname, /^\/api\/applications\/([^/]+)\/interview-invite$/);
  if (inviteAction && method === 'POST') {
    return json(res, 201, buildInterviewInvite(db, user, inviteAction[0], config.publicBaseUrl));
  }
  // Self-hosted payments / ledger
  if (method === 'GET' && pathname === '/api/payments') {
    return json(res, 200, listPaymentsAndLedger(db, user));
  }
  const paymentIntent = routeMatch(pathname, /^\/api\/invoices\/([^/]+)\/payment-intents$/);
  if (paymentIntent && method === 'POST') {
    const body = await readJson(req);
    return json(res, 201, createPaymentIntent(db, user, paymentIntent[0], body.method));
  }
  const paymentConfirm = routeMatch(pathname, /^\/api\/payment-intents\/([^/]+)\/confirm$/);
  if (paymentConfirm && method === 'POST') {
    const body = await readJson(req);
    return json(res, 200, confirmPayment(db, user, paymentConfirm[0], body));
  }
  const paymentRefund = routeMatch(pathname, /^\/api\/payments\/([^/]+)\/refund$/);
  if (paymentRefund && method === 'POST') {
    const body = await readJson(req);
    return json(res, 200, refundPayment(db, user, paymentRefund[0], body));
  }
  // Self-hosted OIDC clients + SCIM tokens
  if (method === 'GET' && pathname === '/api/oidc/clients') return json(res, 200, { clients: listOidcClients(db, user) });
  if (method === 'POST' && pathname === '/api/oidc/clients') {
    const body = await readJson(req);
    return json(res, 201, createOidcClient(db, user, body));
  }
  if (method === 'POST' && pathname === '/api/scim/token') return json(res, 200, ensureScimToken(db, user));
  if (method === 'POST' && pathname === '/api/scim/token/rotate') return json(res, 200, rotateScimToken(db, user));
  if (method === 'GET' && pathname === '/api/api-keys') return json(res, 200, { keys: listApiKeys(db, user) });
  if (method === 'POST' && pathname === '/api/api-keys') {
    const body = await readJson(req);
    return json(res, 201, createApiKey(db, user, body));
  }
  const apiKeyAction = routeMatch(pathname, /^\/api\/api-keys\/([^/]+)$/);
  if (apiKeyAction && method === 'DELETE') {
    return json(res, 200, revokeApiKey(db, user, apiKeyAction[0]));
  }
  if (method === 'GET' && pathname === '/api/platform/overview') {
    return json(res, 200, { ...platformOverview(db, user), revenue: platformRevenue(db, user) });
  }
  if (method === 'GET' && pathname === '/api/platform/invoices') {
    return json(res, 200, { invoices: listInvoices(db, user, searchParams.get('tenant') || null) });
  }
  const invoiceCreate = routeMatch(pathname, /^\/api\/platform\/tenants\/([^/]+)\/invoice$/);
  if (invoiceCreate && method === 'POST') {
    return json(res, 201, createCurrentInvoice(db, user, invoiceCreate[0]));
  }
  const invoicePaid = routeMatch(pathname, /^\/api\/platform\/invoices\/([^/]+)\/pay$/);
  if (invoicePaid && method === 'POST') {
    const body = await readJson(req);
    return json(res, 200, markInvoicePaid(db, user, invoicePaid[0], body));
  }
  if (method === 'GET' && pathname === '/api/platform/plans') {
    if (!user.is_platform_admin) throw new HttpError(403, 'FORBIDDEN', '仅平台管理员可以查看套餐。');
    return json(res, 200, { plans: listPlans(db) });
  }
  const platformTenant = routeMatch(pathname, /^\/api\/platform\/tenants\/([^/]+)$/);
  if (platformTenant) {
    if (method === 'GET') return json(res, 200, platformTenantDetail(db, user, platformTenant[0]));
    if (method === 'PATCH') {
      const body = await readJson(req);
      return json(res, 200, updateSubscription(db, user, platformTenant[0], body));
    }
  }
  if (method === 'GET' && pathname === '/api/sessions') {
    return json(res, 200, {
      sessions: listSessions(db, user, {
        status: searchParams.get('status') || undefined,
        q: searchParams.get('q') || undefined,
      }),
    });
  }
  if (method === 'POST' && pathname === '/api/sessions') {
    const body = await readJson(req);
    return json(res, 201, createSession(db, config, user, body));
  }
  const observerRemove = routeMatch(pathname, /^\/api\/sessions\/([^/]+)\/observers\/([^/]+)$/);
  if (observerRemove && method === 'DELETE') {
    return json(res, 200, removeObserver(db, user, observerRemove[0], observerRemove[1]));
  }
  const sessionAction = routeMatch(pathname, /^\/api\/sessions\/([^/]+)(?:\/([^/]+))?$/);
  if (sessionAction) {
    const [sessionId, action] = sessionAction;
    if (action === 'observers' && method === 'GET') {
      return json(res, 200, { observers: listObservers(db, user, sessionId) });
    }
    if (action === 'observers' && method === 'POST') {
      const body = await readJson(req);
      return json(res, 201, addObserver(db, user, sessionId, body.observer_id));
    }
    if (action === 'brief' && method === 'POST') {
      return json(res, 200, await runCandidateBrief(db, config, user, sessionId));
    }
    if (action === 'audio' && method === 'GET') {
      streamAudio(req, res, db, user, sessionId);
      return;
    }
    if (action === 'audio' && method === 'POST') {
      const session = getSessionForUser(db, user, sessionId);
      const filename = searchParams.get('filename') || 'audio';
      const temp = await readAudioToTemp(req, config);
      try {
        const stored = storeAudio(db, config, user, session, {
          tempPath: temp.tempPath,
          filename,
          mime: req.headers['content-type'] || 'application/octet-stream',
          size: temp.size,
          sha256: temp.sha256,
        });
        return json(res, 201, { ok: true, assetId: stored.assetId });
      } finally {
        if (fs.existsSync(temp.tempPath)) fs.unlinkSync(temp.tempPath);
      }
    }
    if (method === 'GET' && !action) return json(res, 200, getSessionDetail(db, config, user, sessionId));
    if (method === 'POST' && action === 'consent-link') {
      return json(res, 200, rotateConsentLink(db, config, user, sessionId));
    }
    if (method === 'POST' && action === 'transcribe') {
      const session = getSessionForUser(db, user, sessionId);
      await transcribeSession(db, config, user, session);
      return json(res, 200, getSessionDetail(db, config, user, sessionId));
    }
    if (method === 'POST' && action === 'demo-transcribe') {
      const session = getSessionForUser(db, user, sessionId);
      return json(res, 200, await demoTranscribeSession(db, config, user, session));
    }
    if (method === 'POST' && action === 'evaluate') {
      const session = getSessionForUser(db, user, sessionId);
      return json(res, 200, await evaluateSession(db, config, user, session));
    }
    if (method === 'POST' && action === 'manual') {
      const body = await readJson(req);
      return json(res, 200, manualComplete(db, config, user, sessionId, body.notes));
    }
    if (method === 'GET' && action === 'export') {
      const format = searchParams.get('format') === 'json' ? 'json' : 'csv';
      const result = exportSession(db, user, sessionId, format)[format];
      return send(res, 200, result.body, {
        'Content-Type': result.contentType,
        'Content-Disposition': `attachment; filename="${encodeURIComponent(result.filename)}"`,
      });
    }
  }
  const evaluationItem = routeMatch(pathname, /^\/api\/evaluations\/([^/]+)\/items\/([^/]+)$/);
  if (evaluationItem && method === 'PATCH') {
    const [evaluationId, itemId] = evaluationItem;
    const body = await readJson(req);
    return json(res, 200, {
      item: updateEvaluationItem(db, user, evaluationId, itemId, body),
      evaluation: getEvaluation(db, user, evaluationId),
    });
  }
  const evaluationAction = routeMatch(pathname, /^\/api\/evaluations\/([^/]+)(?:\/([^/]+))?$/);
  if (evaluationAction) {
    const [evaluationId, action] = evaluationAction;
    if (method === 'GET' && !action) return json(res, 200, getEvaluation(db, user, evaluationId));
    if (method === 'POST' && action === 'submit') {
      return json(res, 200, submitEvaluation(db, user, evaluationId));
    }
  }
  if (method === 'GET' && pathname === '/api/audit') {
    return json(res, 200, {
      logs: listAudit(db, user, {
        limit: searchParams.get('limit') || 100,
        action: searchParams.get('action') || undefined,
        sessionId: searchParams.get('session') || undefined,
      }),
    });
  }
  if (method === 'GET' && pathname === '/api/audit/export') {
    const result = exportAudit(db, user, { action: searchParams.get('action') || undefined });
    return send(res, 200, result.body, {
      'Content-Type': result.contentType,
      'Content-Disposition': `attachment; filename*=UTF-8''${encodeURIComponent(result.filename)}`,
    });
  }
  if (method === 'GET' && pathname === '/api/platform/audit') {
    return json(res, 200, {
      logs: listPlatformAudit(db, user, {
        limit: searchParams.get('limit') || 200,
        action: searchParams.get('action') || undefined,
        tenantId: searchParams.get('tenant') || undefined,
      }),
    });
  }
  throw new HttpError(404, 'NOT_FOUND', '接口不存在。');
}

export function createApp(options = {}) {
  const config = getConfig(options.config || {});
  const { db } = createDb({
    dataDir: config.dataDir,
    demoPassword: config.demoPassword,
    seed: options.seed !== false,
  });
  const server = http.createServer(async (req, res) => {
    securityHeaders(res);
    const url = new URL(req.url || '/', `http://${req.headers.host || 'localhost'}`);
    const pathname = decodeURIComponent(url.pathname);
    try {
      if (pathname.startsWith('/api/')) {
        await handleApi(req, res, pathname, url.searchParams, db, config);
      } else if (req.method === 'GET') {
        await serveStatic(req, res, pathname);
      } else {
        throw new HttpError(405, 'METHOD_NOT_ALLOWED', 'Method not allowed');
      }
    } catch (error) {
      if (res.headersSent) {
        res.destroy(error);
        return;
      }
      if (error instanceof HttpError) {
        json(res, error.status, { error: { code: error.code, message: error.message } });
      } else if (error instanceof BillingError || error?.name === 'BillingError') {
        json(res, error.status || 400, { error: { code: error.code || 'BILLING_ERROR', message: error.message } });
      } else if (error instanceof UsageError || error?.name === 'UsageError') {
        json(res, error.status || 400, { error: { code: error.code || 'USAGE_ERROR', message: error.message } });
      } else if (error?.name === 'ProviderError' || error?.status === 502 || error?.status === 503) {
        json(res, error.status || 502, {
          error: { code: error.code || 'PROVIDER_ERROR', message: error.message || '外部服务不可用。' },
        });
      } else {
        console.error('[interviewos] unhandled error', error);
        json(res, 500, { error: { code: 'INTERNAL_ERROR', message: '服务内部错误。' } });
      }
    }
  });
  return {
    server,
    db,
    config,
    async close() {
      await new Promise((resolve) => {
        server.close(resolve);
        server.closeAllConnections?.();
      });
      db.close();
    },
  };
}

const isMain = process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href;
if (isMain) {
  const app = createApp();
  app.server.listen(app.config.port, app.config.host, () => {
    console.log(
      `InterviewOS Evidence Core listening on ${app.config.publicBaseUrl} | ASR=${app.config.asr.provider} LLM=${app.config.llm.provider}`,
    );
    if (app.config.asr.provider === 'mock' || app.config.llm.provider === 'mock') {
      console.log('Mock providers active. See docs/CONFIGURATION.md before using real candidate audio.');
    }
  });
}
