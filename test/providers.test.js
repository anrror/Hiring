import { test } from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { evaluateTranscript, transcribeAudio } from '../src/providers.js';
import { DEFAULT_RUBRIC } from '../src/db.js';

async function jsonServer(handler) {
  const requests = [];
  const server = http.createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const request = { method: req.method, url: req.url, headers: req.headers, body: Buffer.concat(chunks) };
    requests.push(request);
    await handler(request, res);
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  return {
    server,
    requests,
    url: `http://127.0.0.1:${server.address().port}`,
    close: () => new Promise((resolve) => server.close(resolve)),
  };
}

test('OpenAI-compatible ASR adapter sends multipart and parses segments', async () => {
  const fake = await jsonServer(async (req, res) => {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ segments: [{ speaker: 'candidate', start_ms: 0, end_ms: 1000, text: '候选人回答' }] }));
  });
  const temp = path.join(os.tmpdir(), `asr-${Date.now()}.wav`);
  fs.writeFileSync(temp, Buffer.from('RIFF-demo'));
  try {
    const result = await transcribeAudio({
      config: {
        asr: { provider: 'openai', baseUrl: `${fake.url}/v1`, apiKey: 'test-key', model: 'fake-asr', language: 'zh' },
      },
      filePath: temp,
      filename: 'demo.wav',
    });
    assert.equal(result.provider, 'openai:fake-asr');
    assert.equal(result.segments[0].text, '候选人回答');
    assert.equal(fake.requests.length, 1);
    assert.equal(fake.requests[0].url, '/v1/audio/transcriptions');
    assert.equal(fake.requests[0].headers.authorization, 'Bearer test-key');
    assert.match(fake.requests[0].headers['content-type'], /multipart\/form-data/);
  } finally {
    fs.rmSync(temp, { force: true });
    await fake.close();
  }
});

test('Deepgram adapter maps utterances to segments', async () => {
  const fake = await jsonServer(async (req, res) => {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(
      JSON.stringify({
        results: {
          utterances: [
            { speaker: 0, start: 0, end: 1.5, transcript: '第一段', confidence: 0.9 },
            { speaker: 1, start: 2, end: 4, transcript: '第二段', confidence: 0.8 },
          ],
        },
      }),
    );
  });
  const temp = path.join(os.tmpdir(), `asr-${Date.now()}.wav`);
  fs.writeFileSync(temp, Buffer.from('RIFF-demo'));
  try {
    const result = await transcribeAudio({
      config: {
        asr: { provider: 'deepgram' },
        deepgram: { apiKey: 'test-key', model: 'nova-3', language: 'zh-CN', endpoint: fake.url },
      },
      filePath: temp,
      filename: 'demo.wav',
    });
    assert.equal(result.segments.length, 2);
    assert.equal(result.segments[0].speaker, 'speaker_0');
    assert.equal(result.segments[1].text, '第二段');
    assert.match(fake.requests[0].url, /\/v1\/listen\?/);
    assert.match(fake.requests[0].url, /diarize=true/);
    assert.equal(fake.requests[0].headers.authorization, 'Token test-key');
  } finally {
    fs.rmSync(temp, { force: true });
    await fake.close();
  }
});

test('OpenAI-compatible LLM adapter validates evidence and strips interviewer evidence', async () => {
  const fake = await jsonServer(async (req, res) => {
    const content = JSON.stringify({
      summary: '模型草稿',
      recommendation: 'none',
      items: [
        {
          competency: 'problem_solving',
          score: 4,
          confidence: 0.8,
          evidence: [
            { segment_id: 's2', quote: '我先把延迟拆成采集、计算、查询三段' },
            { segment_id: 's1', quote: '请讲一个你负责的复杂项目' },
          ],
          missing: [],
          summary: '有拆解。',
        },
      ],
    });
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ choices: [{ message: { content } }] }));
  });
  try {
    const result = await evaluateTranscript({
      config: {
        llm: { provider: 'openai', baseUrl: `${fake.url}/v1`, apiKey: 'test-key', model: 'fake-llm', temperature: 0.2 },
      },
      rubric: { competencies: DEFAULT_RUBRIC.competencies },
      segments: [
        { id: 's1', speaker: 'interviewer', text: '请讲一个你负责的复杂项目', start_ms: 0, end_ms: 1000 },
        { id: 's2', speaker: 'candidate', text: '我先把延迟拆成采集、计算、查询三段', start_ms: 2000, end_ms: 5000 },
        { id: 's3', speaker: 'candidate', text: '其他回答', start_ms: 6000, end_ms: 8000 },
      ],
    });
    assert.equal(result.evaluator_version, 'openai-compatible:fake-llm');
    const item = result.items.find((i) => i.competency === 'problem_solving');
    assert.equal(item.evidence.length, 1);
    assert.equal(item.evidence[0].segment_id, 's2');
    assert.equal(item.evidence[0].quote, '我先把延迟拆成采集、计算、查询三段');
    assert.ok(result.items.some((i) => i.competency === 'ownership' && i.score === null));
    assert.equal(fake.requests.length, 1);
    assert.equal(fake.requests[0].url, '/v1/chat/completions');
  } finally {
    await fake.close();
  }
});

test('provider configuration errors are explicit and never silently fake success', async () => {
  await assert.rejects(
    () =>
      transcribeAudio({
        config: { asr: { provider: 'openai', baseUrl: '', apiKey: '', model: '', language: 'zh' } },
        filePath: '/missing.wav',
        filename: 'x.wav',
      }),
    (error) => error.code === 'ASR_NOT_CONFIGURED' && error.status === 503,
  );
  await assert.rejects(
    () =>
      transcribeAudio({
        config: { asr: { provider: 'tencent' } },
        filePath: '/missing.wav',
        filename: 'x.wav',
      }),
    (error) => error.code === 'TENCENT_ASR_NOT_ENABLED' && error.status === 503,
  );
});
