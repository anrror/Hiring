import { HttpError, auditLog, nowIsoString } from './services.js';
import { ensureAiQuota } from './quota.js';

function basicAuth(username, password = '') {
  return 'Basic ' + Buffer.from(`${username}:${password}`).toString('base64');
}

/**
 * Greenhouse Harvest v3 uses OAuth2 client credentials:
 * POST {authUrl}/token  Basic(clientId:clientSecret)  grant_type=client_credentials&sub=userId
 * Then GET {baseUrl}/v3/jobs with Bearer token.
 * Docs: https://harvestdocs.greenhouse.io/docs/authentication
 */
async function fetchGreenhouseJobs(config) {
  const gh = config.ats?.greenhouse || {};
  if (!gh.clientId || !gh.clientSecret || !gh.userId) {
    throw new HttpError(
      503,
      'ATS_NOT_CONFIGURED',
      'Greenhouse 需要 GREENHOUSE_CLIENT_ID、GREENHOUSE_CLIENT_SECRET、GREENHOUSE_USER_ID（Site Admin 用户）。见 docs/CONFIGURATION.md。',
    );
  }
  const tokenResponse = await fetch(`${gh.authUrl.replace(/\/$/, '')}/token`, {
    method: 'POST',
    headers: {
      Authorization: basicAuth(gh.clientId, gh.clientSecret),
      'Content-Type': 'application/x-www-form-urlencoded',
    },
    body: new URLSearchParams({ grant_type: 'client_credentials', sub: String(gh.userId) }),
    signal: AbortSignal.timeout(30_000),
  });
  const tokenBody = await tokenResponse.json().catch(() => ({}));
  if (!tokenResponse.ok || !tokenBody.access_token) {
    throw new HttpError(
      502,
      'ATS_AUTH_FAILED',
      `Greenhouse OAuth 失败（${tokenResponse.status}）。请检查 Client ID/Secret、用户 ID 与 Site Admin 权限。`,
    );
  }
  const jobsResponse = await fetch(`${gh.baseUrl.replace(/\/$/, '')}/v3/jobs`, {
    headers: { Authorization: `Bearer ${tokenBody.access_token}`, Accept: 'application/json' },
    signal: AbortSignal.timeout(30_000),
  });
  if (!jobsResponse.ok) {
    throw new HttpError(502, 'ATS_LIST_FAILED', `Greenhouse 职位列表失败（${jobsResponse.status}）。`);
  }
  const payload = await jobsResponse.json();
  const jobs = payload.jobs || payload.items || [];
  return {
    provider: 'greenhouse',
    jobs: jobs.map((job) => ({
      external_id: String(job.id ?? job.external_id ?? ''),
      title: job.title || job.name || '',
      location: job.location?.name || '',
      status: job.status || '',
      department: job.department?.name || '',
      raw: job,
    })),
  };
}

/**
 * Ashby uses HTTP Basic with the API key as username and an empty password.
 * Docs: https://developers.ashbyhq.com/docs/authentication
 * Endpoint used: POST {baseUrl}/job.list with Accept: application/json; version=1
 */
async function fetchAshbyJobs(config) {
  const ashby = config.ats?.ashby || {};
  if (!ashby.apiKey) {
    throw new HttpError(503, 'ATS_NOT_CONFIGURED', 'Ashby 需要 ASHBY_API_KEY；在 Ashby 后台创建 API Key 并授予 job/candidate 只读权限。见 docs/CONFIGURATION.md。');
  }
  const response = await fetch(`${ashby.baseUrl.replace(/\/$/, '')}/job.list`, {
    method: 'POST',
    headers: {
      Authorization: basicAuth(ashby.apiKey),
      Accept: 'application/json; version=1',
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ limit: 100 }),
    signal: AbortSignal.timeout(30_000),
  });
  if (!response.ok) {
    throw new HttpError(502, 'ATS_LIST_FAILED', `Ashby job.list 失败（${response.status}）。请检查 API Key 有效性。`);
  }
  const payload = await response.json();
  const jobs = payload.results || [];
  return {
    provider: 'ashby',
    jobs: jobs.map((job) => ({
      external_id: String(job.id || ''),
      title: job.title || '',
      location: job.location || '',
      status: job.status || '',
      department: job.departmentName || '',
      raw: job,
    })),
  };
}

/**
 * Moka API is HTTP Basic (API Key as username). Paths are tenant-specific and
 * provided via MOKA_JOBS_PATH; we do not assume a public base URL.
 */
async function fetchMokaJobs(config) {
  const moka = config.ats?.moka || {};
  if (!moka.baseUrl || !moka.apiKey || !moka.jobsPath) {
    throw new HttpError(
      503,
      'ATS_NOT_CONFIGURED',
      'Moka 需要 MOKA_BASE_URL、MOKA_API_KEY、MOKA_JOBS_PATH（Moka 导师/CSM 提供）；当前不猜测地址，不伪造连接。',
    );
  }
  const response = await fetch(`${moka.baseUrl.replace(/\/$/, '')}${moka.jobsPath.startsWith('/') ? '' : '/'}${moka.jobsPath}`, {
    headers: {
      Authorization: basicAuth(moka.apiKey),
      Accept: 'application/json',
    },
    signal: AbortSignal.timeout(30_000),
  });
  if (!response.ok) {
    throw new HttpError(502, 'ATS_LIST_FAILED', `Moka 职位列表失败（${response.status}）。请检查 API Key 与接口路径。`);
  }
  const payload = await response.json();
  const jobs = payload.data?.jobs || payload.data || payload.jobs || [];
  return {
    provider: 'moka',
    jobs: (Array.isArray(jobs) ? jobs : []).map((job) => ({
      external_id: String(job.id || job.jobId || ''),
      title: job.title || job.jobTitle || '',
      location: job.location || job.city || '',
      status: job.status || '',
      department: job.department || job.deptName || '',
      raw: job,
    })),
  };
}

export async function syncAtsJobs(db, config, user, provider) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以同步 ATS 职位。');
  }
  const normalized = String(provider || '').toLowerCase();
  let result;
  if (normalized === 'greenhouse') result = await fetchGreenhouseJobs(config);
  else if (normalized === 'ashby') result = await fetchAshbyJobs(config);
  else if (normalized === 'moka') result = await fetchMokaJobs(config);
  else throw new HttpError(400, 'VALIDATION', 'ATS 供应商必须是 greenhouse / ashby / moka。');

  const timestamp = nowIsoString();
  let created = 0;
  let updated = 0;
  for (const external of result.jobs) {
    if (!external.title) continue;
    const existing = db
      .prepare('SELECT id FROM jobs WHERE tenant_id = ? AND title = ? AND created_by = ? LIMIT 1')
      .get(user.tenant_id, external.title, user.id);
    if (existing) {
      updated += 1;
      continue;
    }
    const id = `job_${normalized}_${external.external_id || Date.now()}_${created}`;
    db.prepare(
      `INSERT INTO jobs (id, tenant_id, title, dept, location, headcount, salary_min, salary_max, jd, requirements_json,
         status, approval_status, hiring_manager_id, recruiter_id, rubric_id, created_by, scheduled_start, created_at, updated_at)
       VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
    ).run(
      id,
      user.tenant_id,
      external.title,
      external.department || null,
      external.location || null,
      1,
      null,
      null,
      null,
      '[]',
      'draft',
      'pending_approval',
      user.id,
      user.id,
      null,
      user.id,
      null,
      timestamp,
      timestamp,
    );
    created += 1;
  }
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'ats.synced',
    entityType: 'ats',
    entityId: normalized,
    metadata: { created, updated, total: result.jobs.length },
  });
  return { provider: normalized, created, updated, total: result.jobs.length };
}

/**
 * Import ATS candidates into the tenant talent pool (authorized ATS only).
 * Greenhouse: GET {baseUrl}/v3/candidates; Ashby: POST {baseUrl}/candidate.list;
 * Moka: paths are tenant-specific, so only configured path is called.
 */
export async function importAtsCandidates(db, config, user, provider) {
  if (!['admin', 'recruiter'].includes(user.role)) {
    throw new HttpError(403, 'FORBIDDEN', '只有管理员或招聘官可以导入 ATS 候选人。');
  }
  const normalized = String(provider || '').toLowerCase();
  let fetched;
  if (normalized === 'greenhouse') {
    const gh = config.ats?.greenhouse || {};
    if (!gh.clientId || !gh.clientSecret || !gh.userId) {
      throw new HttpError(503, 'ATS_NOT_CONFIGURED', 'Greenhouse 缺 GREENHOUSE_CLIENT_ID/SECRET/USER_ID；见 docs/CONFIGURATION.md。');
    }
    const tokenResponse = await fetch(`${gh.authUrl.replace(/\/$/, '')}/token`, {
      method: 'POST',
      headers: { Authorization: basicAuth(gh.clientId, gh.clientSecret), 'Content-Type': 'application/x-www-form-urlencoded' },
      body: new URLSearchParams({ grant_type: 'client_credentials', sub: String(gh.userId) }),
      signal: AbortSignal.timeout(30_000),
    });
    const tokenBody = await tokenResponse.json().catch(() => ({}));
    if (!tokenResponse.ok || !tokenBody.access_token) {
      throw new HttpError(502, 'ATS_AUTH_FAILED', `Greenhouse OAuth 失败（${tokenResponse.status}）。`);
    }
    const response = await fetch(`${gh.baseUrl.replace(/\/$/, '')}/v3/candidates?per_page=100`, {
      headers: { Authorization: `Bearer ${tokenBody.access_token}`, Accept: 'application/json' },
      signal: AbortSignal.timeout(30_000),
    });
    if (!response.ok) throw new HttpError(502, 'ATS_LIST_FAILED', `Greenhouse 候选人列表失败（${response.status}）。`);
    const payload = await response.json();
    fetched = (payload.candidates || payload.items || []).map((candidate) => ({
      external_id: String(candidate.id || ''),
      name: [candidate.first_name, candidate.last_name].filter(Boolean).join(' ') || candidate.name || '',
      email: (candidate.email_addresses || [])[0]?.value || candidate.email || null,
      headline: '',
      source: 'greenhouse',
    }));
  } else if (normalized === 'ashby') {
    const ashby = config.ats?.ashby || {};
    if (!ashby.apiKey) throw new HttpError(503, 'ATS_NOT_CONFIGURED', 'Ashby 缺 ASHBY_API_KEY。');
    const response = await fetch(`${ashby.baseUrl.replace(/\/$/, '')}/candidate.list`, {
      method: 'POST',
      headers: { Authorization: basicAuth(ashby.apiKey), Accept: 'application/json; version=1', 'Content-Type': 'application/json' },
      body: JSON.stringify({ limit: 100 }),
      signal: AbortSignal.timeout(30_000),
    });
    if (!response.ok) throw new HttpError(502, 'ATS_LIST_FAILED', `Ashby candidate.list 失败（${response.status}）。`);
    const payload = await response.json();
    fetched = (payload.results || []).map((candidate) => ({
      external_id: String(candidate.id || ''),
      name: candidate.name || '',
      email: candidate.email || candidate.primaryEmail?.value || null,
      headline: candidate.title || '',
      source: 'ashby',
    }));
  } else if (normalized === 'moka') {
    const moka = config.ats?.moka || {};
    if (!moka.baseUrl || !moka.apiKey || !moka.candidatesPath) {
      throw new HttpError(503, 'ATS_NOT_CONFIGURED', 'Moka 缺 MOKA_BASE_URL / MOKA_API_KEY / MOKA_CANDIDATES_PATH（由 Moka CSM 提供）。');
    }
    const response = await fetch(`${moka.baseUrl.replace(/\/$/, '')}${moka.candidatesPath.startsWith('/') ? '' : '/'}${moka.candidatesPath}`, {
      headers: { Authorization: basicAuth(moka.apiKey), Accept: 'application/json' },
      signal: AbortSignal.timeout(30_000),
    });
    if (!response.ok) throw new HttpError(502, 'ATS_LIST_FAILED', `Moka 候选人列表失败（${response.status}）。`);
    const payload = await response.json();
    const rows = payload.data?.candidates || payload.data || payload.candidates || [];
    fetched = (Array.isArray(rows) ? rows : []).map((candidate) => ({
      external_id: String(candidate.id || candidate.candidateId || ''),
      name: candidate.name || candidate.candidateName || '',
      email: candidate.email || null,
      headline: candidate.title || candidate.jobTitle || '',
      source: 'moka',
    }));
  } else {
    throw new HttpError(400, 'VALIDATION', 'ATS 供应商必须是 greenhouse / ashby / moka。');
  }

  let added = 0;
  let skipped = 0;
  const timestamp = nowIsoString();
  for (const candidate of fetched) {
    if (!candidate.name) {
      skipped += 1;
      continue;
    }
    const existing = db
      .prepare('SELECT id FROM talent_pool WHERE tenant_id = ? AND ((email IS NOT NULL AND lower(email) = lower(?)) OR name = ?)')
      .get(user.tenant_id, candidate.email || '', candidate.name);
    if (existing) {
      skipped += 1;
      continue;
    }
    db.prepare(
      'INSERT INTO talent_pool (id, tenant_id, name, email, headline, skills_json, location, source, notes, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)',
    ).run(
      `talent_${normalized}_${candidate.external_id || Date.now()}_${added}`,
      user.tenant_id,
      candidate.name,
      candidate.email,
      candidate.headline,
      '[]',
      null,
      normalized,
      'ATS 导入；需人工确认',
      user.id,
      timestamp,
      timestamp,
    );
    added += 1;
  }
  auditLog(db, {
    tenantId: user.tenant_id,
    actorType: 'user',
    actorId: user.id,
    action: 'ats.candidates_imported',
    entityType: 'ats',
    entityId: normalized,
    metadata: { added, skipped, total: fetched.length },
  });
  return { provider: normalized, added, skipped, total: fetched.length };
}
