import fs from 'node:fs';
import path from 'node:path';
import process from 'node:process';

export class ProviderError extends Error {
  constructor(code, message, status = 502) {
    super(message);
    this.name = 'ProviderError';
    this.code = code;
    this.status = status;
  }
}

function clamp(value, min, max) {
  const n = Number(value);
  if (!Number.isFinite(n)) return null;
  return Math.min(max, Math.max(min, n));
}

function readFixture() {
  const file = path.resolve(process.cwd(), 'fixtures/demo-interview.json');
  const data = JSON.parse(fs.readFileSync(file, 'utf8'));
  return data.segments;
}

function normalizeSegments(segments, provider) {
  return segments.map((segment, index) => ({
    speaker: segment.speaker || 'unknown',
    channel: segment.channel || 'unknown',
    start_ms: Number.isFinite(Number(segment.start_ms)) ? Number(segment.start_ms) : 0,
    end_ms: Number.isFinite(Number(segment.end_ms)) ? Number(segment.end_ms) : 0,
    text: String(segment.text || '').trim(),
    confidence: segment.confidence === undefined ? null : clamp(segment.confidence, 0, 1),
    seq: index,
    provider,
  }));
}

export async function demoTranscript() {
  const segments = normalizeSegments(readFixture(), 'mock');
  return {
    provider: 'mock:fixture',
    segments,
    usage: { provider: 'mock', audio_minutes: fixtureMinutes(segments), cost_usd: 0 },
  };
}

function fixtureMinutes(segments) {
  const maxEnd = Math.max(0, ...segments.map((segment) => Number(segment.end_ms) || 0));
  return maxEnd / 60000;
}

/**
 * Mock ASR is deliberately deterministic and clearly marked in the UI.
 * It returns a fixture transcript for local product testing; it must not be
 * presented as a real transcription of a user's recording.
 */
export async function transcribeAudio({ config, filePath, filename }) {
  const provider = config.asr.provider;
  if (provider === 'mock') {
    const segments = normalizeSegments(readFixture(), 'mock');
    return {
      provider: `mock:${config.asr.model || 'fixture'}`,
      segments,
      usage: { provider: 'mock', audio_minutes: fixtureMinutes(segments), cost_usd: 0 },
    };
  }
  if (provider === 'openai') {
    return transcribeOpenAICompatible({ config, filePath, filename });
  }
  if (provider === 'deepgram') {
    return transcribeDeepgram({ config, filePath });
  }
  if (provider === 'tencent') {
    throw new ProviderError(
      'TENCENT_ASR_NOT_ENABLED',
      'Tencent ASR adapter is intentionally not enabled in this MVP. See docs/CONFIGURATION.md for the exact required credentials and API; use Mock, OpenAI-compatible, or Deepgram now.',
      503,
    );
  }
  throw new ProviderError('ASR_PROVIDER_UNKNOWN', `Unknown ASR_PROVIDER: ${provider}`, 500);
}

async function transcribeOpenAICompatible({ config, filePath, filename }) {
  if (!config.asr.baseUrl || !config.asr.apiKey || !config.asr.model) {
    throw new ProviderError(
      'ASR_NOT_CONFIGURED',
      'OpenAI-compatible ASR requires ASR_BASE_URL, ASR_API_KEY and ASR_MODEL.',
      503,
    );
  }
  const file = await fs.promises.readFile(filePath);
  const form = new FormData();
  form.append('file', new Blob([file]), filename || path.basename(filePath));
  form.append('model', config.asr.model);
  if (config.asr.language) form.append('language', config.asr.language);
  form.append('response_format', 'json');
  const response = await fetch(`${config.asr.baseUrl.replace(/\/$/, '')}/audio/transcriptions`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${config.asr.apiKey}` },
    body: form,
    signal: AbortSignal.timeout(180_000),
  });
  const bodyText = await response.text();
  let data;
  try {
    data = JSON.parse(bodyText);
  } catch {
    throw new ProviderError('ASR_BAD_RESPONSE', `ASR returned non-JSON (${response.status})`, 502);
  }
  if (!response.ok) {
    throw new ProviderError('ASR_REQUEST_FAILED', data.error?.message || `ASR failed (${response.status})`, 502);
  }
  const usage = { provider: 'openai-compatible', audio_minutes: Number(data.duration || 0) / 60, cost_usd: 0 };
  if (Array.isArray(data.segments)) {
    const segments = normalizeSegments(data.segments, 'openai');
    return {
      provider: `openai:${config.asr.model}`,
      segments,
      usage: { ...usage, audio_minutes: usage.audio_minutes || fixtureMinutes(segments) },
    };
  }
  if (!data.text) {
    throw new ProviderError('ASR_EMPTY_RESPONSE', 'ASR returned no text.', 502);
  }
  return {
    provider: `openai:${config.asr.model}`,
    segments: normalizeSegments(
      [{ speaker: 'unknown', channel: 'unknown', start_ms: 0, end_ms: 0, text: data.text, confidence: null }],
      'openai',
    ),
    usage,
  };
}

async function transcribeDeepgram({ config, filePath }) {
  if (!config.deepgram.apiKey) {
    throw new ProviderError('DEEPGRAM_NOT_CONFIGURED', 'Deepgram requires DEEPGRAM_API_KEY.', 503);
  }
  const file = await fs.promises.readFile(filePath);
  const url = new URL('/v1/listen', config.deepgram.endpoint);
  url.searchParams.set('model', config.deepgram.model);
  url.searchParams.set('language', config.deepgram.language);
  url.searchParams.set('diarize', 'true');
  url.searchParams.set('smart_format', 'true');
  url.searchParams.set('punctuate', 'true');
  url.searchParams.set('utterances', 'true');
  const response = await fetch(url, {
    method: 'POST',
    headers: {
      Authorization: `Token ${config.deepgram.apiKey}`,
      'Content-Type': 'application/octet-stream',
    },
    body: file,
    signal: AbortSignal.timeout(180_000),
  });
  const data = await response.json().catch(() => ({}));
  if (!response.ok) {
    throw new ProviderError('DEEPGRAM_REQUEST_FAILED', data.err_msg || `Deepgram failed (${response.status})`, 502);
  }
  const utterances = data.results?.utterances;
  if (Array.isArray(utterances) && utterances.length) {
    const segments = utterances.map((u, idx) => ({
      speaker: u.speaker === undefined ? 'unknown' : `speaker_${u.speaker}`,
      channel: 'unknown',
      start_ms: Math.round((u.start || 0) * 1000),
      end_ms: Math.round((u.end || 0) * 1000),
      text: u.transcript || '',
      confidence: u.confidence ?? null,
      seq: idx,
    }));
    const audioMinutes = Math.max(0, ...segments.map((s) => s.end_ms)) / 60000;
    return {
      provider: `deepgram:${config.deepgram.model}`,
      segments: normalizeSegments(segments, 'deepgram'),
      usage: { provider: 'deepgram', audio_minutes: audioMinutes, cost_usd: 0 },
    };
  }
  const text = data.results?.channels?.[0]?.alternatives?.[0]?.transcript;
  if (!text) throw new ProviderError('DEEPGRAM_EMPTY_RESPONSE', 'Deepgram returned no transcript.', 502);
  const duration = Number(data.metadata?.duration || 0);
  return {
    provider: `deepgram:${config.deepgram.model}`,
    segments: normalizeSegments([{ speaker: 'unknown', text }], 'deepgram'),
    usage: { provider: 'deepgram', audio_minutes: Number.isFinite(duration) ? duration / 60 : 0, cost_usd: 0 },
  };
}

function evidenceFromSegment(segment, quote) {
  return {
    segment_id: segment.id,
    quote: quote && segment.text.includes(quote) ? quote : segment.text,
    start_ms: segment.start_ms,
    end_ms: segment.end_ms,
    speaker: segment.speaker,
    channel: segment.channel,
  };
}

/**
 * Deterministic, rule-based mock evaluator. It is intentionally transparent:
 * it never claims to be a real model, and it always asks for human review.
 */
export function mockEvaluation({ rubric, segments }) {
  const candidateSegments = segments.filter(
    (segment) => segment.speaker === 'candidate' || segment.speaker === 'unknown' || String(segment.speaker).startsWith('speaker_'),
  );
  const items = rubric.competencies.map((competency) => {
    const scored = candidateSegments
      .map((segment) => {
        const hits = (competency.keywords || []).filter((keyword) =>
          segment.text.toLowerCase().includes(keyword.toLowerCase()),
        );
        return { segment, hits };
      })
      .filter((item) => item.hits.length > 0)
      .sort((a, b) => b.hits.length - a.hits.length || b.segment.text.length - a.segment.text.length);
    if (!scored.length) {
      return {
        competency: competency.key,
        title: competency.title,
        score: null,
        confidence: 0.2,
        evidence: [],
        missing: ['缺少与该项能力相关的具体证据'],
        summary: '当前转录中没有找到足够的证据，需要人工追问或标记“证据不足”。',
        human_review_required: true,
      };
    }
    const top = scored.slice(0, 2);
    const hitCount = top.reduce((sum, item) => sum + item.hits.length, 0);
    const score = Math.min(5, 2 + Math.min(3, Math.ceil(hitCount / 2)));
    const confidence = Math.min(0.9, 0.55 + hitCount * 0.06);
    return {
      competency: competency.key,
      title: competency.title,
      score,
      confidence: Number(confidence.toFixed(2)),
      evidence: top.map((item) => evidenceFromSegment(item.segment, item.segment.text)),
      missing: [],
      summary: `找到 ${top.length} 段相关证据（关键词命中 ${hitCount} 次）；该分数仅为草稿，需人工复核。`,
      human_review_required: true,
    };
  });
  return {
    evaluator_version: 'mock-rules-1.0',
    summary: '基于当前转录的规则化草稿。AI 不输出录用或淘汰结论，所有评分必须人工复核。',
    recommendation: items.some((item) => !item.evidence.length) ? 'insufficient_evidence' : 'none',
    items,
  };
}

function extractJson(text) {
  const raw = String(text || '').trim();
  const withoutFence = raw.replace(/^```(?:json)?\s*/i, '').replace(/\s*```$/, '');
  const start = withoutFence.indexOf('{');
  const end = withoutFence.lastIndexOf('}');
  if (start === -1 || end === -1 || end < start) {
    throw new ProviderError('LLM_BAD_JSON', 'The model did not return a JSON object.', 502);
  }
  try {
    return JSON.parse(withoutFence.slice(start, end + 1));
  } catch {
    throw new ProviderError('LLM_BAD_JSON', 'The model returned invalid JSON.', 502);
  }
}

async function chatCompletionDetailed({ config, messages, jsonMode = true }) {
  if (!config.llm.baseUrl || !config.llm.apiKey || !config.llm.model) {
    throw new ProviderError(
      'LLM_NOT_CONFIGURED',
      'OpenAI-compatible LLM requires LLM_BASE_URL, LLM_API_KEY and LLM_MODEL.',
      503,
    );
  }
  const base = config.llm.baseUrl.replace(/\/$/, '');
  const model = config.llm.model;
  const makePayload = (withJsonMode) => {
    const payload = {
      model,
      temperature: config.llm.temperature,
      messages,
      ...(withJsonMode ? { response_format: { type: 'json_object' } } : {}),
    };
    if (config.llm.maxTokens) payload.max_tokens = config.llm.maxTokens;
    return payload;
  };
  async function call(withJsonMode) {
    const response = await fetch(`${base}/chat/completions`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${config.llm.apiKey}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify(makePayload(withJsonMode)),
      signal: AbortSignal.timeout(180_000),
    });
    const bodyText = await response.text();
    let data;
    try {
      data = JSON.parse(bodyText);
    } catch {
      throw new ProviderError('LLM_BAD_RESPONSE', `LLM returned non-JSON (${response.status})`, 502);
    }
    if (!response.ok) {
      throw new ProviderError('LLM_REQUEST_FAILED', data.error?.message || `LLM failed (${response.status})`, 502);
    }
    const content = data.choices?.[0]?.message?.content;
    if (!content) throw new ProviderError('LLM_EMPTY_RESPONSE', 'LLM returned an empty response.', 502);
    return {
      content,
      usage: {
        provider: 'openai-compatible',
        prompt_tokens: Number(data.usage?.prompt_tokens || 0),
        completion_tokens: Number(data.usage?.completion_tokens || 0),
        cost_usd: 0,
      },
    };
  }
  try {
    return await call(jsonMode);
  } catch (error) {
    if (jsonMode && error instanceof ProviderError && error.code === 'LLM_REQUEST_FAILED') {
      // Some compatible gateways do not support response_format. Retry once without it.
      return await call(false);
    }
    throw error;
  }
}

async function chatCompletion({ config, messages, jsonMode = true }) {
  return (await chatCompletionDetailed({ config, messages, jsonMode })).content;
}

/**
 * Generic, auditable agent prompt helper. Identical to the evaluator path:
 * real providers when configured, deterministic mock content otherwise.
 */
export async function runAgentPrompt({ config, messages, jsonMode = true, mockContent }) {
  if (config.llm.provider === 'mock') {
    const content = typeof mockContent === 'function' ? mockContent() : mockContent;
    return {
      content,
      usage: { provider: 'mock', prompt_tokens: 0, completion_tokens: 0, cost_usd: 0 },
    };
  }
  if (config.llm.provider !== 'openai') {
    throw new ProviderError('LLM_PROVIDER_UNKNOWN', `Unknown LLM_PROVIDER: ${config.llm.provider}`, 500);
  }
  return chatCompletionDetailed({ config, messages, jsonMode });
}

export async function evaluateTranscript({ config, rubric, segments }) {
  if (config.llm.provider === 'mock') {
    return { ...mockEvaluation({ rubric, segments }), provider: 'mock', usage: { provider: 'mock', prompt_tokens: 0, completion_tokens: 0, cost_usd: 0 } };
  }
  if (config.llm.provider !== 'openai') {
    throw new ProviderError('LLM_PROVIDER_UNKNOWN', `Unknown LLM_PROVIDER: ${config.llm.provider}`, 500);
  }
  const prompt = [
    '你是面试官的证据整理助手，不做录用或淘汰决定。',
    '请只依据用户提供的转录与 rubric 输出严格 JSON；不得编造不存在的引文或事实。',
    '没有证据的能力项必须输出 "score": null、空 evidence、missing 说明。',
    '证据优先使用候选人自己的陈述，不要把面试官的提问当作候选人能力证据（除非该提问本身是情境题作答）。',
    '每个 evidence 的 quote 必须是该 segment 原文的连续子串（逐字复制，不要改写）。',
    '输出结构：{"summary":"...", "recommendation":"none"|"insufficient_evidence", "items":[{"competency":"key","score":1-5|null,"confidence":0-1,"evidence":[{"segment_id":"...","quote":"..."}],"missing":["..."],"summary":"..."}]}',
    `Rubric:\n${JSON.stringify(rubric.competencies, null, 2)}`,
    `Transcript:\n${segments.map((s) => `[${s.id}] ${s.speaker}: ${s.text}`).join('\n')}`,
  ].join('\n\n');
  const completion = await chatCompletionDetailed({
    config,
    messages: [
      { role: 'system', content: '你只做结构化证据整理，不输出 hire/no_hire，不调用任何工具。' },
      { role: 'user', content: prompt },
    ],
    jsonMode: true,
  });
  const raw = extractJson(completion.content);
  return {
    ...normalizeLLMEvaluation({ raw, rubric, segments, model: config.llm.model }),
    usage: completion.usage,
  };
}

function normalizeLLMEvaluation({ raw, rubric, segments, model }) {
  const segmentById = new Map(segments.map((s) => [s.id, s]));
  const rawItems = Array.isArray(raw.items) ? raw.items : [];
  const items = rubric.competencies.map((competency) => {
    const found = rawItems.find((item) => item.competency === competency.key);
    if (!found) {
      return {
        competency: competency.key,
        title: competency.title,
        score: null,
        confidence: 0.2,
        evidence: [],
        missing: ['模型未返回该项能力的判断'],
        summary: '缺少该能力项的结构化结果，需人工补充。',
        human_review_required: true,
      };
    }
    const evidence = [];
    for (const candidate of Array.isArray(found.evidence) ? found.evidence : []) {
      const segment = segmentById.get(candidate.segment_id);
      if (!segment) continue;
      if (segment.speaker === 'interviewer') continue;
      const quote = String(candidate.quote || '');
      if (quote && segment.text.includes(quote)) {
        evidence.push(evidenceFromSegment(segment, quote));
      }
    }
    const reviewRequired = evidence.length === 0 || Boolean(found.missing?.length);
    const score = evidence.length ? clamp(found.score, 1, 5) : null;
    return {
      competency: competency.key,
      title: competency.title,
      score,
      confidence: found.confidence === undefined ? null : clamp(found.confidence, 0, 1),
      evidence: evidence.slice(0, 3),
      missing: Array.isArray(found.missing) ? found.missing.map(String).slice(0, 5) : [],
      summary: String(found.summary || ''),
      human_review_required: reviewRequired,
    };
  });
  return {
    evaluator_version: `openai-compatible:${model}`,
    summary: String(raw.summary || 'AI 草稿已生成，需人工复核。'),
    recommendation: items.some((item) => !item.evidence.length) ? 'insufficient_evidence' : 'none',
    items,
  };
}
