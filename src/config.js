import fs from 'node:fs';
import path from 'node:path';
import process from 'node:process';

/**
 * Minimal .env loader. Real deployment should use the platform's secret manager;
 * this keeps the local MVP zero-dependency and explicit about every external key.
 */
export function loadEnvFile(file = '.env') {
  const full = path.resolve(process.cwd(), file);
  if (!fs.existsSync(full)) return;
  const text = fs.readFileSync(full, 'utf8');
  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith('#')) continue;
    const eq = line.indexOf('=');
    if (eq < 1) continue;
    const key = line.slice(0, eq).trim();
    let value = line.slice(eq + 1).trim();
    if (
      (value.startsWith('"') && value.endsWith('"')) ||
      (value.startsWith("'") && value.endsWith("'"))
    ) {
      value = value.slice(1, -1);
    }
    if (process.env[key] === undefined) process.env[key] = value;
  }
}

function bool(value, fallback) {
  if (value === undefined || value === '') return fallback;
  return ['1', 'true', 'yes', 'on'].includes(String(value).toLowerCase());
}

function num(value, fallback) {
  const n = Number(value);
  return Number.isFinite(n) ? n : fallback;
}

export function getConfig(overrides = {}) {
  loadEnvFile();
  const port = num(overrides.PORT ?? process.env.PORT, 3000);
  const host = overrides.HOST ?? process.env.HOST ?? '127.0.0.1';
  const publicBaseUrl =
    overrides.PUBLIC_BASE_URL ??
    process.env.PUBLIC_BASE_URL ??
    `http://${host}:${port}`;
  const dataDir = path.resolve(
    overrides.DATA_DIR ?? process.env.DATA_DIR ?? path.join(process.cwd(), 'data'),
  );
  const config = {
    appName: overrides.APP_NAME ?? process.env.APP_NAME ?? 'InterviewOS AI Hiring OS',
    env: overrides.NODE_ENV ?? process.env.NODE_ENV ?? 'development',
    host,
    port,
    publicBaseUrl: publicBaseUrl.replace(/\/$/, ''),
    dataDir,
    uploadDir: path.join(dataDir, 'uploads'),
    dbFile: path.join(dataDir, 'interviewos.db'),
    demoPassword: overrides.DEMO_PASSWORD ?? process.env.DEMO_PASSWORD ?? 'DemoPass123!',
    sessionTtlHours: num(overrides.SESSION_TTL_HOURS ?? process.env.SESSION_TTL_HOURS, 12),
    consentTtlDays: num(overrides.CONSENT_TTL_DAYS ?? process.env.CONSENT_TTL_DAYS, 7),
    consentTextVersion:
      overrides.CONSENT_TEXT_VERSION ?? process.env.CONSENT_TEXT_VERSION ?? 'v1',
    enableDemoEndpoints: bool(
      overrides.ENABLE_DEMO_ENDPOINTS ?? process.env.ENABLE_DEMO_ENDPOINTS,
      true,
    ),
    maxAudioMb: num(overrides.MAX_AUDIO_MB ?? process.env.MAX_AUDIO_MB, 200),
    secureCookies: bool(overrides.SECURE_COOKIES ?? process.env.SECURE_COOKIES, false),
    asr: {
      provider: (overrides.ASR_PROVIDER ?? process.env.ASR_PROVIDER ?? 'mock').toLowerCase(),
      baseUrl: overrides.ASR_BASE_URL ?? process.env.ASR_BASE_URL ?? '',
      apiKey: overrides.ASR_API_KEY ?? process.env.ASR_API_KEY ?? '',
      model: overrides.ASR_MODEL ?? process.env.ASR_MODEL ?? '',
      language: overrides.ASR_LANGUAGE ?? process.env.ASR_LANGUAGE ?? 'zh',
    },
    llm: {
      provider: (overrides.LLM_PROVIDER ?? process.env.LLM_PROVIDER ?? 'mock').toLowerCase(),
      baseUrl: overrides.LLM_BASE_URL ?? process.env.LLM_BASE_URL ?? '',
      apiKey: overrides.LLM_API_KEY ?? process.env.LLM_API_KEY ?? '',
      model: overrides.LLM_MODEL ?? process.env.LLM_MODEL ?? '',
      temperature: num(overrides.LLM_TEMPERATURE ?? process.env.LLM_TEMPERATURE, 0.2),
      maxTokens: num(overrides.LLM_MAX_TOKENS ?? process.env.LLM_MAX_TOKENS, 0),
    },
    models: {
      // Model routing: a single OpenAI-compatible endpoint can still use
      // different model ids per role. Empty falls back to LLM_MODEL.
      orchestrator: overrides.LLM_MODEL_ORCHESTRATOR ?? process.env.LLM_MODEL_ORCHESTRATOR ?? '',
      evidence: overrides.LLM_MODEL_EVIDENCE ?? process.env.LLM_MODEL_EVIDENCE ?? '',
      agents: overrides.LLM_MODEL_AGENTS ?? process.env.LLM_MODEL_AGENTS ?? '',
    },
    deepgram: {
      apiKey: overrides.DEEPGRAM_API_KEY ?? process.env.DEEPGRAM_API_KEY ?? '',
      model: overrides.DEEPGRAM_MODEL ?? process.env.DEEPGRAM_MODEL ?? 'nova-3',
      language: overrides.DEEPGRAM_LANGUAGE ?? process.env.DEEPGRAM_LANGUAGE ?? 'zh-CN',
      endpoint:
        overrides.DEEPGRAM_ENDPOINT ?? process.env.DEEPGRAM_ENDPOINT ?? 'https://api.deepgram.com',
    },
    ats: {
      // Exact fields needed by the read-only ATS connectors. Credentials are
      // never committed; the UI surfaces "not configured" until they exist.
      greenhouse: {
        baseUrl: overrides.GREENHOUSE_BASE_URL ?? process.env.GREENHOUSE_BASE_URL ?? 'https://harvest.greenhouse.io',
        authUrl: overrides.GREENHOUSE_AUTH_URL ?? process.env.GREENHOUSE_AUTH_URL ?? 'https://auth.greenhouse.io',
        clientId: overrides.GREENHOUSE_CLIENT_ID ?? process.env.GREENHOUSE_CLIENT_ID ?? '',
        clientSecret: overrides.GREENHOUSE_CLIENT_SECRET ?? process.env.GREENHOUSE_CLIENT_SECRET ?? '',
        userId: overrides.GREENHOUSE_USER_ID ?? process.env.GREENHOUSE_USER_ID ?? '',
      },
      ashby: {
        baseUrl: overrides.ASHBY_BASE_URL ?? process.env.ASHBY_BASE_URL ?? 'https://api.ashbyhq.com',
        apiKey: overrides.ASHBY_API_KEY ?? process.env.ASHBY_API_KEY ?? '',
      },
      moka: {
        baseUrl: overrides.MOKA_BASE_URL ?? process.env.MOKA_BASE_URL ?? '',
        apiKey: overrides.MOKA_API_KEY ?? process.env.MOKA_API_KEY ?? '',
        jobsPath: overrides.MOKA_JOBS_PATH ?? process.env.MOKA_JOBS_PATH ?? '',
        candidatesPath: overrides.MOKA_CANDIDATES_PATH ?? process.env.MOKA_CANDIDATES_PATH ?? '',
      },
    },
    integrations: {
      tencentAsr: {
        secretId: overrides.TENCENT_ASR_SECRET_ID ?? process.env.TENCENT_ASR_SECRET_ID ?? '',
        secretKey: overrides.TENCENT_ASR_SECRET_KEY ?? process.env.TENCENT_ASR_SECRET_KEY ?? '',
        region: overrides.TENCENT_ASR_REGION ?? process.env.TENCENT_ASR_REGION ?? '',
        engine: overrides.TENCENT_ASR_ENGINE ?? process.env.TENCENT_ASR_ENGINE ?? '16k_zh',
        mode: overrides.TENCENT_ASR_MODE ?? process.env.TENCENT_ASR_MODE ?? 'recording_file',
      },
      plaud: {
        clientId: overrides.PLAUD_CLIENT_ID ?? process.env.PLAUD_CLIENT_ID ?? '',
        clientApiKey: overrides.PLAUD_CLIENT_API_KEY ?? process.env.PLAUD_CLIENT_API_KEY ?? '',
        regionDomain: overrides.PLAUD_REGION_DOMAIN ?? process.env.PLAUD_REGION_DOMAIN ?? '',
      },
      telephony: {
        provider: overrides.TELEPHONY_PROVIDER ?? process.env.TELEPHONY_PROVIDER ?? '',
        twilioAccountSid: overrides.TWILIO_ACCOUNT_SID ?? process.env.TWILIO_ACCOUNT_SID ?? '',
        twilioApiKey: overrides.TWILIO_API_KEY ?? process.env.TWILIO_API_KEY ?? '',
        twilioApiSecret: overrides.TWILIO_API_SECRET ?? process.env.TWILIO_API_SECRET ?? '',
        mediaStreamUrl: overrides.TWILIO_MEDIA_STREAM_URL ?? process.env.TWILIO_MEDIA_STREAM_URL ?? '',
      },
    },
    retention: {
      audioDays: num(overrides.RETENTION_DAYS_AUDIO ?? process.env.RETENTION_DAYS_AUDIO, 30),
      transcriptDays: num(
        overrides.RETENTION_DAYS_TRANSCRIPT ?? process.env.RETENTION_DAYS_TRANSCRIPT,
        180,
      ),
      evaluationDays: num(
        overrides.RETENTION_DAYS_EVALUATION ?? process.env.RETENTION_DAYS_EVALUATION,
        365,
      ),
      consentDays: num(
        overrides.RETENTION_DAYS_CONSENT ?? process.env.RETENTION_DAYS_CONSENT,
        730,
      ),
      auditDays: num(overrides.RETENTION_DAYS_AUDIT ?? process.env.RETENTION_DAYS_AUDIT, 730),
    },
  };
  return config;
}

export function describeExternalConfig(config) {
  return {
    asrProvider: config.asr.provider,
    llmProvider: config.llm.provider,
    asrConfigured: config.asr.provider === 'mock' ? true : Boolean(config.asr.apiKey && config.asr.model),
    llmConfigured: config.llm.provider === 'mock' ? true : Boolean(config.llm.apiKey && config.llm.model),
    deepgramConfigured: Boolean(config.deepgram.apiKey),
    atsConfigured: {
      greenhouse: Boolean(config.ats?.greenhouse?.clientId && config.ats?.greenhouse?.clientSecret && config.ats?.greenhouse?.userId),
      ashby: Boolean(config.ats?.ashby?.apiKey),
      moka: Boolean(config.ats?.moka?.baseUrl && config.ats?.moka?.apiKey && config.ats?.moka?.jobsPath),
    },
    tencentConfigured: Boolean(config.integrations.tencentAsr.secretId && config.integrations.tencentAsr.secretKey),
    plaudConfigured: Boolean(config.integrations.plaud.clientId && config.integrations.plaud.clientApiKey),
    telephonyConfigured: Boolean(config.integrations.telephony.provider),
    demoEndpoints: config.enableDemoEndpoints,
  };
}
