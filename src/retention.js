import fs from 'node:fs';
import path from 'node:path';
import { newId } from './db.js';

function nowIso() {
  return new Date().toISOString();
}

function auditRetention(db, { tenantId, action, entityId, metadata }) {
  db.prepare(
    `INSERT INTO audit_logs (id, tenant_id, actor_type, actor_id, action, entity_type, entity_id, metadata_json, created_at)
     VALUES (?,?,?,?,?,?,?,?,?)`,
  ).run(
    newId('audit'),
    tenantId,
    'system',
    null,
    action,
    'session',
    entityId || null,
    JSON.stringify(metadata || {}),
    nowIso(),
  );
}

function unlink(file) {
  try {
    if (file && fs.existsSync(file)) fs.unlinkSync(file);
  } catch {
    // Best-effort; DB rows are still removed and the event is audited.
  }
}

function cutoffIso(now, days) {
  return new Date(now.getTime() - days * 86_400_000).toISOString();
}

/**
 * Conservative Evidence Core retention:
 * 1) delete audio files older than audioDays;
 * 2) delete transcripts older than transcriptDays only when no scorecard exists
 *    (a scorecard needs its evidence transcript);
 * 3) purge whole sessions older than evaluationDays, cascading consent/transcripts/scorecards.
 *
 * Audit logs are append-only by database trigger and are intentionally not auto-deleted.
 * Consent records follow the session purge. The configured consentDays/auditDays values
 * are reserved for a later archival policy that must not break the append-only guarantee.
 */
export function runRetention(db, config, now = new Date()) {
  const result = { audioDeleted: 0, transcriptsDeleted: 0, sessionsPurged: 0 };
  const audioCutoff = cutoffIso(now, config.retention.audioDays);
  const transcriptCutoff = cutoffIso(now, config.retention.transcriptDays);
  const sessionCutoff = cutoffIso(now, config.retention.evaluationDays);

  db.exec('BEGIN');
  try {
    const audioRows = db
      .prepare(
        `SELECT a.id, a.session_id, a.path, s.tenant_id
         FROM audio_assets a JOIN sessions s ON s.id = a.session_id
         WHERE a.created_at < ?`,
      )
      .all(audioCutoff);
    for (const row of audioRows) {
      unlink(path.resolve(row.path));
      db.prepare('DELETE FROM audio_assets WHERE id = ?').run(row.id);
      auditRetention(db, {
        tenantId: row.tenant_id,
        action: 'retention.audio_deleted',
        entityId: row.session_id,
        metadata: { audio_id: row.id, days: config.retention.audioDays },
      });
      result.audioDeleted += 1;
    }

    const transcriptRows = db
      .prepare(
        `SELECT t.id, t.session_id, t.version, s.tenant_id
         FROM transcripts t JOIN sessions s ON s.id = t.session_id
         WHERE t.created_at < ?
           AND NOT EXISTS (SELECT 1 FROM evaluations e WHERE e.session_id = t.session_id)`,
      )
      .all(transcriptCutoff);
    for (const row of transcriptRows) {
      db.prepare('DELETE FROM transcripts WHERE id = ?').run(row.id);
      auditRetention(db, {
        tenantId: row.tenant_id,
        action: 'retention.transcript_deleted',
        entityId: row.session_id,
        metadata: { transcript_id: row.id, version: row.version, days: config.retention.transcriptDays },
      });
      result.transcriptsDeleted += 1;
    }

    const sessions = db
      .prepare('SELECT id, tenant_id, status, created_at FROM sessions WHERE created_at < ?')
      .all(sessionCutoff);
    for (const row of sessions) {
      auditRetention(db, {
        tenantId: row.tenant_id,
        action: 'retention.session_purged',
        entityId: row.id,
        metadata: { status: row.status, days: config.retention.evaluationDays },
      });
      db.prepare('DELETE FROM sessions WHERE id = ?').run(row.id);
      result.sessionsPurged += 1;
    }

    db.exec('COMMIT');
  } catch (error) {
    db.exec('ROLLBACK');
    throw error;
  }
  return result;
}
