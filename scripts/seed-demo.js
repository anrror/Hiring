import { getConfig } from '../src/config.js';
import { createDb } from '../src/db.js';
import {
  applyConsent,
  createSession,
  demoTranscribeSession,
  evaluateSession,
  getSessionForUser,
  submitEvaluation,
  updateEvaluationItem,
} from '../src/services.js';

const config = getConfig();
const { db } = createDb({ dataDir: config.dataDir, demoPassword: config.demoPassword, seed: true });
try {
  const existing = db
    .prepare("SELECT id FROM sessions WHERE title = '演示：证据闭环（Mock）' LIMIT 1")
    .get();
  if (existing) {
    // Idempotent demo seeding: replace only the explicitly named demo session.
    db.prepare('DELETE FROM sessions WHERE id = ?').run(existing.id);
  }
  const user = db
    .prepare(
      `SELECT u.*, t.name AS tenant_name
       FROM users u JOIN tenants t ON t.id = u.tenant_id
       WHERE u.email = 'recruiter@demo.local'`,
    )
    .get();
  const session = createSession(db, config, user, {
    title: '演示：证据闭环（Mock）',
    candidate_name: '演示候选人',
    candidate_email: 'demo-candidate@example.com',
    job_title: '高级后端工程师',
    mode: 'video',
    rubric_id: 'rubric-a-tech',
  });
  const token = new URL(session.candidate_link).pathname.split('/').pop();
  applyConsent(db, config, token, {
    decision: 'grant',
    scopes: ['record', 'transcribe', 'ai_evaluate'],
    method: 'web_link',
    note: '本地演示数据；Mock 供应商，不是真实候选人录音。',
  });
  const row = getSessionForUser(db, user, session.id);
  await demoTranscribeSession(db, config, user, row);
  const transcribedRow = getSessionForUser(db, user, session.id);
  const evaluated = await evaluateSession(db, config, user, transcribedRow);
  for (const item of evaluated.evaluation.items) {
    updateEvaluationItem(db, user, evaluated.evaluation.id, item.id, {
      human_score: item.score,
      human_note: '演示数据：已按证据复核。',
      reviewed: true,
    });
  }
  const submitted = submitEvaluation(db, user, evaluated.evaluation.id);
  console.log(
    JSON.stringify(
      {
        sessionId: session.id,
        candidateLink: session.candidate_link,
        evaluationStatus: submitted.status,
        humanFinal: submitted.human_final,
        note: 'Mock ASR/LLM 演示数据；生产前必须配置真实供应商并替换证据。',
      },
      null,
      2,
    ),
  );
} finally {
  db.close();
}
