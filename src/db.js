import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { DatabaseSync } from 'node:sqlite';
import { hashPassword } from './security.js';

export const DEFAULT_RUBRIC = {
  name: '通用面试评估',
  jobFamily: '通用',
  version: 'v1',
  competencies: [
    {
      key: 'problem_solving',
      title: '问题拆解与解决',
      description: '能否把复杂问题拆成可验证的部分，找到根因并评估方案。',
      keywords: ['拆', '根因', '方案', '验证', '延迟', '复盘', '数据'],
      anchors: {
        1: '几乎没有结构，只给结论。',
        2: '能描述问题，但分析和验证不完整。',
        3: '能拆解问题并说明方案取舍。',
        4: '能基于数据定位根因，并验证结果。',
        5: '能定义问题边界、设计验证路径并沉淀可复用方法。',
      },
    },
    {
      key: 'ownership',
      title: '主人翁意识',
      description: '是否主动承担结果、推动落地并为结果负责。',
      keywords: ['我负责', '推动', '承担', '上线', '结果', '落地', 'owner', '负责'],
      anchors: {
        1: '只描述参与，无法说明个人贡献。',
        2: '能说明部分贡献，但缺少结果。',
        3: '能说明自己负责的部分和结果。',
        4: '能主动推动跨团队落地，并对结果复盘。',
        5: '能在不确定中设定目标、承担责任并带来可复用改进。',
      },
    },
    {
      key: 'collaboration',
      title: '跨团队协作',
      description: '是否能对齐目标、处理分歧、推动共识。',
      keywords: ['跨团队', '对齐', '协作', '共识', '分歧', '推动', '沟通'],
      anchors: {
        1: '只描述自己，未体现协作。',
        2: '提到协作但未说明分歧处理。',
        3: '能说明协作对象和推进方式。',
        4: '能处理分歧、建立共识并推动结果。',
        5: '能设计协作机制，降低长期协作成本。',
      },
    },
    {
      key: 'communication',
      title: '清晰表达',
      description: '能否结构化、简洁、有证据地表达。',
      keywords: ['先说结论', '背景', '结果', '指标', '复盘', '第一', '第二'],
      anchors: {
        1: '表达跳跃，难以理解。',
        2: '能说清事实，但缺少结构。',
        3: '表达基本结构化，能说清背景与结果。',
        4: '结论先行，证据与取舍清楚。',
        5: '能根据听众调整表达，并让复杂问题易于决策。',
      },
    },
  ],
};

export const SALES_RUBRIC = {
  name: '销售/门店评估',
  jobFamily: '销售/门店',
  version: 'v1',
  competencies: [
    {
      key: 'customer_focus',
      title: '客户导向',
      description: '是否能识别客户真实需求，并把体验/结果放到决策中心。',
      keywords: ['客户', '需求', '满意', '复购', '投诉', '体验'],
      anchors: {
        1: '只从自己角度描述，未关注客户。',
        2: '能说出客户需求，但缺少验证。',
        3: '能识别客户需求并给出对应动作。',
        4: '能用客户反馈/数据验证方案并调整。',
        5: '能建立可复用的客户洞察或服务机制。',
      },
    },
    {
      key: 'ownership',
      title: '结果负责',
      description: '是否主动承担目标、推动执行并对结果复盘。',
      keywords: ['我负责', '目标', '结果', '承担', '复盘', '达成'],
      anchors: {
        1: '只描述参与，无法说明贡献。',
        2: '能说明做了什么，但缺少结果。',
        3: '能说明自己负责的目标和结果。',
        4: '能主动推动并在未达标时复盘。',
        5: '能在压力下设定目标并带来可复用改进。',
      },
    },
    {
      key: 'communication',
      title: '清晰表达',
      description: '能否结构化表达、用事实和数字说明问题。',
      keywords: ['结论', '背景', '需求', '方案', '数据', '复盘'],
      anchors: {
        1: '表达跳跃，难以理解。',
        2: '能说清事实，但结构不清晰。',
        3: '能结构化说明背景、动作与结果。',
        4: '结论先行，能用数据支撑取舍。',
        5: '能根据对方调整表达，推动决策。',
      },
    },
    {
      key: 'collaboration',
      title: '协作推动',
      description: '是否能与同事/门店/总部对齐目标并处理分歧。',
      keywords: ['协作', '跨团队', '对齐', '推动', '共识', '配合'],
      anchors: {
        1: '未体现协作。',
        2: '提到协作，但未说明如何推进。',
        3: '能说明协作对象与方式。',
        4: '能处理分歧并推动结果。',
        5: '能建立机制，降低长期协作成本。',
      },
    },
  ],
};

export const TECHNICAL_RUBRIC = {
  name: '技术岗位评估',
  jobFamily: '技术',
  version: 'v1',
  competencies: [
    {
      key: 'system_design',
      title: '系统设计',
      description: '能否在约束下做架构取舍，说明容量、可靠性与演进路径。',
      keywords: ['架构', '取舍', '容量', '可靠性', '扩展', '降级', '延迟', '数据'],
      anchors: {
        1: '无法说明系统边界。',
        2: '能描述组件，但取舍不清。',
        3: '能给出可工作的方案和主要取舍。',
        4: '能覆盖容量/可靠性/成本并说明演进。',
        5: '能在强约束下设计可验证、可演进的方案。',
      },
    },
    {
      key: 'debugging',
      title: '问题定位',
      description: '能否基于证据定位问题、验证假设并防止复发。',
      keywords: ['日志', '指标', '假设', '验证', '根因', '复现', '监控', '延迟'],
      anchors: {
        1: '只能猜测，没有验证。',
        2: '能描述现象，缺少证据链。',
        3: '能提出假设并做基本验证。',
        4: '能用数据定位根因并防复发。',
        5: '能建立可复用的诊断方法或工具。',
      },
    },
    {
      key: 'ownership',
      title: '主人翁意识',
      description: '是否对交付结果负责，能推动跨团队落地。',
      keywords: ['我负责', '推动', '上线', '结果', '落地', '承担', '复盘'],
      anchors: {
        1: '只描述参与。',
        2: '能说明部分贡献。',
        3: '能说明负责的部分和结果。',
        4: '能推动跨团队落地并复盘。',
        5: '能在不确定中设定目标并带来改进。',
      },
    },
    {
      key: 'collaboration',
      title: '协作与影响',
      description: '能否对齐目标、处理分歧、影响他人。',
      keywords: ['跨团队', '对齐', '共识', '分歧', '推动', '沟通'],
      anchors: {
        1: '未体现协作。',
        2: '提到协作但无分歧处理。',
        3: '能说明协作方式。',
        4: '能处理分歧并推动结果。',
        5: '能建立机制或影响组织。',
      },
    },
  ],
};

function addColumnIfMissing(db, table, column, definition) {
  const cols = db.prepare(`PRAGMA table_info(${table})`).all();
  if (!cols.some((c) => c.name === column)) {
    db.exec(`ALTER TABLE ${table} ADD COLUMN ${column} ${definition}`);
  }
}

export function initSchema(db) {
  db.exec(`
    PRAGMA foreign_keys = ON;
    CREATE TABLE IF NOT EXISTS tenants (
      id TEXT PRIMARY KEY,
      name TEXT NOT NULL,
      slug TEXT UNIQUE,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS users (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL REFERENCES tenants(id),
      email TEXT NOT NULL,
      name TEXT NOT NULL,
      role TEXT NOT NULL CHECK (role IN ('admin','recruiter','interviewer','observer','auditor')),
      password_hash TEXT NOT NULL,
      active INTEGER NOT NULL DEFAULT 1,
      created_at TEXT NOT NULL,
      UNIQUE (tenant_id, email)
    );
    CREATE TABLE IF NOT EXISTS auth_sessions (
      token_hash TEXT PRIMARY KEY,
      user_id TEXT NOT NULL REFERENCES users(id),
      expires_at TEXT NOT NULL,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS rubrics (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL REFERENCES tenants(id),
      name TEXT NOT NULL,
      job_family TEXT,
      version TEXT NOT NULL,
      competencies_json TEXT NOT NULL,
      created_by TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS sessions (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL REFERENCES tenants(id),
      title TEXT NOT NULL,
      candidate_name TEXT NOT NULL,
      candidate_email TEXT,
      job_title TEXT NOT NULL,
      mode TEXT NOT NULL CHECK (mode IN ('onsite','video')),
      status TEXT NOT NULL,
      consent_token TEXT NOT NULL,
      consent_token_expires_at TEXT NOT NULL,
      interviewer_id TEXT NOT NULL REFERENCES users(id),
      created_by TEXT NOT NULL REFERENCES users(id),
      rubric_id TEXT NOT NULL REFERENCES rubrics(id),
      scheduled_at TEXT,
      manual_notes TEXT,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS consents (
      id TEXT PRIMARY KEY,
      session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
      scope TEXT NOT NULL CHECK (scope IN ('record','transcribe','ai_evaluate')),
      status TEXT NOT NULL CHECK (status IN ('granted','refused','revoked')),
      method TEXT NOT NULL,
      text_version TEXT NOT NULL,
      participant_type TEXT NOT NULL,
      participant_name TEXT,
      ip TEXT,
      user_agent TEXT,
      note TEXT,
      created_at TEXT NOT NULL,
      revoked_at TEXT
    );
    CREATE TABLE IF NOT EXISTS audio_assets (
      id TEXT PRIMARY KEY,
      session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
      filename TEXT NOT NULL,
      mime TEXT,
      size INTEGER NOT NULL,
      sha256 TEXT,
      path TEXT NOT NULL,
      uploaded_by TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS transcripts (
      id TEXT PRIMARY KEY,
      session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
      version INTEGER NOT NULL,
      provider TEXT NOT NULL,
      status TEXT NOT NULL,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS segments (
      id TEXT PRIMARY KEY,
      transcript_id TEXT NOT NULL REFERENCES transcripts(id) ON DELETE CASCADE,
      session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
      seq INTEGER NOT NULL,
      speaker TEXT NOT NULL,
      channel TEXT,
      start_ms INTEGER NOT NULL,
      end_ms INTEGER NOT NULL,
      text TEXT NOT NULL,
      confidence REAL,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS evaluations (
      id TEXT PRIMARY KEY,
      session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
      transcript_id TEXT NOT NULL REFERENCES transcripts(id) ON DELETE CASCADE,
      rubric_id TEXT NOT NULL REFERENCES rubrics(id),
      status TEXT NOT NULL,
      evaluator_version TEXT NOT NULL,
      summary TEXT,
      recommendation TEXT NOT NULL DEFAULT 'none',
      human_final INTEGER NOT NULL DEFAULT 0,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS evaluation_items (
      id TEXT PRIMARY KEY,
      evaluation_id TEXT NOT NULL REFERENCES evaluations(id) ON DELETE CASCADE,
      competency TEXT NOT NULL,
      title TEXT NOT NULL,
      score INTEGER,
      human_score INTEGER,
      confidence REAL,
      evidence_json TEXT NOT NULL DEFAULT '[]',
      missing_json TEXT NOT NULL DEFAULT '[]',
      summary TEXT,
      human_note TEXT,
      reviewed INTEGER NOT NULL DEFAULT 0,
      human_review_required INTEGER NOT NULL DEFAULT 1,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS evaluation_revisions (
      id TEXT PRIMARY KEY,
      evaluation_id TEXT NOT NULL REFERENCES evaluations(id) ON DELETE CASCADE,
      version INTEGER NOT NULL,
      snapshot_json TEXT NOT NULL,
      created_by TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS plans (
      id TEXT PRIMARY KEY,
      code TEXT NOT NULL UNIQUE,
      name TEXT NOT NULL,
      price_cny INTEGER NOT NULL,
      seats INTEGER NOT NULL,
      ai_hours REAL NOT NULL,
      active_jobs INTEGER NOT NULL DEFAULT 0,
      channels INTEGER NOT NULL DEFAULT 0,
      features_json TEXT NOT NULL DEFAULT '[]',
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS subscriptions (
      tenant_id TEXT PRIMARY KEY REFERENCES tenants(id),
      plan_id TEXT NOT NULL REFERENCES plans(id),
      seats INTEGER NOT NULL,
      ai_hours REAL NOT NULL,
      period_start TEXT NOT NULL,
      period_end TEXT NOT NULL,
      status TEXT NOT NULL DEFAULT 'active',
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS usage_events (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      metric TEXT NOT NULL,
      quantity REAL NOT NULL,
      unit TEXT NOT NULL,
      source TEXT NOT NULL,
      ref_type TEXT,
      ref_id TEXT,
      idempotency_key TEXT NOT NULL UNIQUE,
      billable INTEGER NOT NULL DEFAULT 1,
      provider TEXT,
      provider_cost_usd REAL,
      metadata_json TEXT NOT NULL DEFAULT '{}',
      occurred_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS hiring_memory (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      kind TEXT NOT NULL,
      title TEXT NOT NULL,
      content TEXT NOT NULL,
      source_type TEXT,
      source_id TEXT,
      active INTEGER NOT NULL DEFAULT 1,
      created_by TEXT,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS agent_runs (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      agent TEXT NOT NULL,
      status TEXT NOT NULL,
      input_json TEXT NOT NULL DEFAULT '{}',
      output_json TEXT NOT NULL DEFAULT '{}',
      steps_json TEXT NOT NULL DEFAULT '[]',
      model TEXT,
      provider TEXT,
      prompt_tokens INTEGER DEFAULT 0,
      completion_tokens INTEGER DEFAULT 0,
      cost_usd REAL DEFAULT 0,
      ref_type TEXT,
      ref_id TEXT,
      needs_approval INTEGER NOT NULL DEFAULT 0,
      approved_by TEXT,
      approved_at TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS channels (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      provider TEXT NOT NULL,
      name TEXT NOT NULL,
      status TEXT NOT NULL,
      account_ref TEXT,
      last_sync_at TEXT,
      config_json TEXT NOT NULL DEFAULT '{}',
      created_by TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS jobs (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      title TEXT NOT NULL,
      dept TEXT,
      location TEXT,
      headcount INTEGER NOT NULL DEFAULT 1,
      salary_min INTEGER,
      salary_max INTEGER,
      jd TEXT,
      requirements_json TEXT NOT NULL DEFAULT '[]',
      status TEXT NOT NULL,
      approval_status TEXT NOT NULL,
      hiring_manager_id TEXT,
      recruiter_id TEXT,
      rubric_id TEXT,
      created_by TEXT NOT NULL,
      scheduled_start TEXT,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS job_postings (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      job_id TEXT NOT NULL,
      channel_id TEXT NOT NULL,
      status TEXT NOT NULL,
      url TEXT,
      note TEXT,
      published_at TEXT,
      last_sync_at TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS candidates (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      name TEXT NOT NULL,
      email TEXT,
      phone TEXT,
      source TEXT,
      resume_text TEXT,
      tags_json TEXT NOT NULL DEFAULT '[]',
      created_by TEXT,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS applications (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      job_id TEXT NOT NULL,
      candidate_id TEXT NOT NULL,
      stage TEXT NOT NULL,
      source TEXT,
      notes TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS talent_pool (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      name TEXT NOT NULL,
      email TEXT,
      headline TEXT,
      skills_json TEXT NOT NULL DEFAULT '[]',
      location TEXT,
      source TEXT,
      notes TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS offers (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      application_id TEXT NOT NULL,
      job_id TEXT NOT NULL,
      title TEXT NOT NULL,
      base_salary INTEGER,
      bonus INTEGER,
      equity TEXT,
      start_date TEXT,
      status TEXT NOT NULL,
      note TEXT,
      created_by TEXT NOT NULL,
      approved_by TEXT,
      approved_at TEXT,
      sent_at TEXT,
      responded_at TEXT,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS invoices (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      period_start TEXT NOT NULL,
      period_end TEXT NOT NULL,
      subtotal_cny REAL NOT NULL DEFAULT 0,
      tax_cny REAL NOT NULL DEFAULT 0,
      total_cny REAL NOT NULL DEFAULT 0,
      status TEXT NOT NULL DEFAULT 'open',
      issued_at TEXT NOT NULL,
      due_at TEXT,
      paid_at TEXT,
      payment_ref TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS invoice_lines (
      id TEXT PRIMARY KEY,
      invoice_id TEXT NOT NULL,
      kind TEXT NOT NULL,
      description TEXT NOT NULL,
      quantity REAL NOT NULL DEFAULT 1,
      unit_price_cny REAL NOT NULL DEFAULT 0,
      amount_cny REAL NOT NULL DEFAULT 0
    );
    CREATE TABLE IF NOT EXISTS api_keys (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      name TEXT NOT NULL,
      prefix TEXT NOT NULL,
      key_hash TEXT NOT NULL UNIQUE,
      scopes_json TEXT NOT NULL DEFAULT '[]',
      active INTEGER NOT NULL DEFAULT 1,
      last_used_at TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL,
      revoked_at TEXT
    );
    CREATE TABLE IF NOT EXISTS interview_proposals (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      application_id TEXT NOT NULL,
      interviewer_id TEXT NOT NULL,
      proposed_at TEXT NOT NULL,
      duration_minutes INTEGER NOT NULL DEFAULT 60,
      status TEXT NOT NULL DEFAULT 'proposed',
      session_id TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS tenant_settings (
      tenant_id TEXT PRIMARY KEY,
      quota_enforcement TEXT NOT NULL DEFAULT 'soft',
      sso_json TEXT NOT NULL DEFAULT '{}',
      branding_json TEXT NOT NULL DEFAULT '{}',
      updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS applicant_consents (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      application_id TEXT NOT NULL,
      candidate_id TEXT NOT NULL,
      text_version TEXT NOT NULL,
      status TEXT NOT NULL,
      ip TEXT,
      user_agent TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS notifications (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      channel TEXT NOT NULL DEFAULT 'local_outbox',
      template TEXT NOT NULL,
      to_email TEXT,
      subject TEXT NOT NULL,
      body TEXT NOT NULL,
      link TEXT,
      status TEXT NOT NULL DEFAULT 'queued',
      ref_type TEXT,
      ref_id TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS payment_intents (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      invoice_id TEXT NOT NULL,
      amount_cny REAL NOT NULL,
      currency TEXT NOT NULL DEFAULT 'CNY',
      status TEXT NOT NULL DEFAULT 'open',
      method TEXT,
      reference TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL,
      confirmed_at TEXT
    );
    CREATE TABLE IF NOT EXISTS payments (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      invoice_id TEXT NOT NULL,
      intent_id TEXT,
      amount_cny REAL NOT NULL,
      method TEXT NOT NULL,
      status TEXT NOT NULL DEFAULT 'succeeded',
      reference TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS refunds (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      payment_id TEXT NOT NULL,
      amount_cny REAL NOT NULL,
      reason TEXT,
      created_by TEXT,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS ledger_entries (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      entry_type TEXT NOT NULL,
      amount_cny REAL NOT NULL,
      direction TEXT NOT NULL DEFAULT 'credit',
      reference TEXT,
      metadata_json TEXT NOT NULL DEFAULT '{}',
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS oidc_clients (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      client_id TEXT NOT NULL UNIQUE,
      client_secret_hash TEXT NOT NULL,
      redirect_uris TEXT NOT NULL DEFAULT '[]',
      active INTEGER NOT NULL DEFAULT 1,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS oidc_codes (
      code TEXT PRIMARY KEY,
      client_id TEXT NOT NULL,
      user_id TEXT NOT NULL,
      redirect_uri TEXT NOT NULL,
      nonce TEXT,
      expires_at TEXT NOT NULL,
      used INTEGER NOT NULL DEFAULT 0,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS scim_tokens (
      tenant_id TEXT PRIMARY KEY,
      token_hash TEXT NOT NULL,
      active INTEGER NOT NULL DEFAULT 1,
      created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS session_observers (
      session_id TEXT NOT NULL,
      user_id TEXT NOT NULL,
      tenant_id TEXT NOT NULL,
      created_by TEXT,
      created_at TEXT NOT NULL,
      PRIMARY KEY (session_id, user_id)
    );
    CREATE TABLE IF NOT EXISTS audit_logs (
      id TEXT PRIMARY KEY,
      tenant_id TEXT NOT NULL,
      actor_type TEXT NOT NULL,
      actor_id TEXT,
      action TEXT NOT NULL,
      entity_type TEXT NOT NULL,
      entity_id TEXT,
      metadata_json TEXT NOT NULL DEFAULT '{}',
      created_at TEXT NOT NULL
    );
    CREATE INDEX IF NOT EXISTS idx_sessions_tenant ON sessions(tenant_id, created_at);
    CREATE INDEX IF NOT EXISTS idx_sessions_interviewer ON sessions(interviewer_id);
    CREATE INDEX IF NOT EXISTS idx_consents_session ON consents(session_id, created_at);
    CREATE INDEX IF NOT EXISTS idx_segments_transcript ON segments(transcript_id, seq);
    CREATE INDEX IF NOT EXISTS idx_audit_tenant ON audit_logs(tenant_id, created_at);
    CREATE TRIGGER IF NOT EXISTS audit_logs_no_update
      BEFORE UPDATE ON audit_logs
      BEGIN SELECT RAISE(ABORT, 'audit_logs is append-only'); END;
    CREATE TRIGGER IF NOT EXISTS audit_logs_no_delete
      BEFORE DELETE ON audit_logs
      BEGIN SELECT RAISE(ABORT, 'audit_logs is append-only'); END;
  `);
  addColumnIfMissing(db, 'sessions', 'manual_notes', 'TEXT');
  addColumnIfMissing(db, 'sessions', 'last_error', 'TEXT');
  addColumnIfMissing(db, 'sessions', 'last_error_stage', 'TEXT');
  addColumnIfMissing(db, 'evaluations', 'human_final', 'INTEGER NOT NULL DEFAULT 0');
  addColumnIfMissing(db, 'evaluation_items', 'reviewed', 'INTEGER NOT NULL DEFAULT 0');
  addColumnIfMissing(db, 'tenants', 'kind', "TEXT NOT NULL DEFAULT 'customer'");
  addColumnIfMissing(db, 'tenants', 'status', "TEXT NOT NULL DEFAULT 'active'");
  addColumnIfMissing(db, 'users', 'is_platform_admin', 'INTEGER NOT NULL DEFAULT 0');
  addColumnIfMissing(db, 'users', 'mfa_secret', 'TEXT');
  addColumnIfMissing(db, 'users', 'mfa_enabled', 'INTEGER NOT NULL DEFAULT 0');
  addColumnIfMissing(db, 'job_postings', 'external_id', 'TEXT');
  db.exec(`
    CREATE INDEX IF NOT EXISTS idx_usage_tenant ON usage_events(tenant_id, metric, occurred_at);
    CREATE INDEX IF NOT EXISTS idx_agent_runs_tenant ON agent_runs(tenant_id, created_at);
    CREATE INDEX IF NOT EXISTS idx_jobs_tenant ON jobs(tenant_id, created_at);
    CREATE INDEX IF NOT EXISTS idx_applications_job ON applications(tenant_id, job_id, stage);
    CREATE INDEX IF NOT EXISTS idx_job_postings_job ON job_postings(job_id, channel_id);
  `);
}

export const PLAN_SEEDS = [
  {
    id: 'plan-ai-team',
    code: 'ai-team',
    name: 'AI Hiring OS · Team',
    price_cny: 39800,
    seats: 10,
    ai_hours: 300,
    active_jobs: 0,
    channels: 2,
    features: ['AI Hiring Desk', 'Job Intake Agent', 'Candidate Brief', 'Hiring Memory', '2 个 ATS 接入'],
  },
  {
    id: 'plan-ai-business',
    code: 'ai-business',
    name: 'AI Hiring OS · Business',
    price_cny: 99800,
    seats: 25,
    ai_hours: 1000,
    active_jobs: 0,
    channels: 5,
    features: ['Team 全部能力', '多团队', 'SSO 预留', '审计导出', '优先支持'],
  },
  {
    id: 'plan-ai-enterprise',
    code: 'ai-enterprise',
    name: 'AI Hiring OS · Enterprise',
    price_cny: 250000,
    seats: 50,
    ai_hours: 3000,
    active_jobs: 0,
    channels: 99,
    features: ['Business 全部能力', '租户私有模型适配', '数据驻留', '专属 CSM/SLA'],
  },
  {
    id: 'plan-suite-starter',
    code: 'suite-starter',
    name: 'Recruiting Suite · Starter',
    price_cny: 19800,
    seats: 5,
    ai_hours: 100,
    active_jobs: 10,
    channels: 2,
    features: ['职位/发布/流程', '官网+微信+2 渠道', '面试证据', '3 个 Rubric'],
  },
  {
    id: 'plan-suite-team',
    code: 'suite-team',
    name: 'Recruiting Suite · Team',
    price_cny: 69800,
    seats: 15,
    ai_hours: 500,
    active_jobs: 30,
    channels: 5,
    features: ['Starter 全部能力', 'Offer/审批', '面试安排', '工作流'],
  },
  {
    id: 'plan-suite-business',
    code: 'suite-business',
    name: 'Recruiting Suite · Business',
    price_cny: 169800,
    seats: 40,
    ai_hours: 2000,
    active_jobs: 0,
    channels: 10,
    features: ['Team 全部能力', 'SSO/SCIM 预留', '审计导出', '招聘数据'],
  },
  {
    id: 'plan-suite-enterprise',
    code: 'suite-enterprise',
    name: 'Recruiting Suite · Enterprise',
    price_cny: 400000,
    seats: 100,
    ai_hours: 5000,
    active_jobs: 0,
    channels: 99,
    features: ['Business 全部能力', '数据驻留', 'API/CSM/SLA'],
  },
];

function startOfMonthIso(now = new Date()) {
  return new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1)).toISOString();
}
function oneYearLaterIso(now = new Date()) {
  return new Date(Date.UTC(now.getUTCFullYear() + 1, now.getUTCMonth(), 1)).toISOString();
}

/**
 * Additive, idempotent seed for the platform layer, plans, subscriptions,
 * demo recruiting data, usage and hiring memory. Safe to run on an existing DB.
 */
export function seedPlatform(db, { demoPassword = 'DemoPass123!' } = {}) {
  const now = new Date();
  const nowIsoValue = now.toISOString();
  const insertPlan = db.prepare(
    'INSERT OR IGNORE INTO plans (id, code, name, price_cny, seats, ai_hours, active_jobs, channels, features_json, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)',
  );
  for (const plan of PLAN_SEEDS) {
    insertPlan.run(
      plan.id,
      plan.code,
      plan.name,
      plan.price_cny,
      plan.seats,
      plan.ai_hours,
      plan.active_jobs,
      plan.channels,
      JSON.stringify(plan.features),
      nowIsoValue,
    );
  }
  db.exec('BEGIN');
  try {
    db.prepare(
      "INSERT OR IGNORE INTO tenants (id, name, slug, kind, status, created_at) VALUES ('tenant-platform', 'InterviewOS 平台', 'platform', 'platform', 'active', ?)",
    ).run(nowIsoValue);
    void demoPassword;
    const password = db
      .prepare("SELECT password_hash FROM users WHERE tenant_id = 'tenant-a' AND role = 'admin'")
      .get();
    if (password) {
      db.prepare(
        `INSERT OR IGNORE INTO users (id, tenant_id, email, name, role, password_hash, active, is_platform_admin, created_at)
         VALUES ('u-platform-admin', 'tenant-platform', 'platform@interviewos.local', '平台管理员', 'admin', ?, 1, 1, ?)`,
      ).run(hashPassword(demoPassword), nowIsoValue);
    }
    const insertSubscription = db.prepare(
      `INSERT OR IGNORE INTO subscriptions (tenant_id, plan_id, seats, ai_hours, period_start, period_end, status, created_at, updated_at)
       VALUES (?,?,?,?,?,?, 'active', ?, ?)`,
    );
    const defaults = [
      ['tenant-a', 'plan-ai-business', 25, 1000],
      ['tenant-b', 'plan-ai-team', 10, 300],
    ];
    for (const [tenantId, planId, seats, aiHours] of defaults) {
      const plan = db.prepare('SELECT * FROM plans WHERE id = ?').get(planId);
      insertSubscription.run(
        tenantId,
        planId,
        seats,
        aiHours,
        startOfMonthIso(now),
        oneYearLaterIso(now),
        nowIsoValue,
        nowIsoValue,
      );
      const channelCount = db.prepare('SELECT COUNT(*) AS n FROM channels WHERE tenant_id = ?').get(tenantId).n;
      if (!channelCount) {
        const insertChannel = db.prepare(
          'INSERT INTO channels (id, tenant_id, provider, name, status, account_ref, last_sync_at, config_json, created_by, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)',
        );
        for (const [suffix, provider, name, status] of [
          ['site', 'career_site', '企业官网', 'available'],
          ['wechat', 'wechat', '微信公众号', 'available'],
          ['boss', 'boss', 'BOSS直聘', 'not_connected'],
          ['liepin', 'liepin', '猎聘', 'not_connected'],
        ]) {
          insertChannel.run(
            `channel-${tenantId}-${suffix}`,
            tenantId,
            provider,
            name,
            status,
            null,
            null,
            '{}',
            'u-a-admin',
            nowIsoValue,
          );
        }
      }
    }
    const jobCount = db.prepare('SELECT COUNT(*) AS n FROM jobs').get().n;
    if (!jobCount) {
      const insertJob = db.prepare(
        `INSERT INTO jobs (id, tenant_id, title, dept, location, headcount, salary_min, salary_max, jd, requirements_json, status, approval_status, hiring_manager_id, recruiter_id, rubric_id, created_by, scheduled_start, created_at, updated_at)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
      );
      const seedJobs = [
        ['job-a-backend', 'tenant-a', '高级后端工程师', '技术部', '上海/远程', 2, 45000, 65000,
          '负责核心交易链路与数据平台的设计和交付，关注分布式系统、稳定性与跨团队协作。',
          ['5 年以上后端经验', '熟悉分布式系统与性能优化', '有跨团队项目推动经验'],
          'recruiting', 'approved', 'u-a-interviewer', 'u-a-recruiter', 'rubric-a-tech', 'u-a-recruiter', null],
        ['job-a-pm', 'tenant-a', '产品经理', '产品部', '上海', 1, 35000, 50000,
          '负责招聘产品与 AI 能力的规划、客户验证与交付协同。',
          ['3 年以上 B 端产品经验', '有 AI/HR SaaS 经验优先'],
          'draft', 'pending_approval', 'u-a-admin', 'u-a-recruiter', 'rubric-a-general', 'u-a-recruiter', null],
        ['job-b-ops', 'tenant-b', '门店运营主管', '零售运营', '杭州', 3, 12000, 18000,
          '负责门店日常运营、人员安排与客户体验提升。',
          ['门店管理经验', '能接受轮班'],
          'recruiting', 'approved', 'u-b-admin', 'u-b-admin', 'rubric-b-sales', 'u-b-admin', null],
      ];
      for (const job of seedJobs) {
        insertJob.run(
          job[0], job[1], job[2], job[3], job[4], job[5], job[6], job[7], job[8],
          JSON.stringify(job[9]), job[10], job[11], job[12], job[13], job[14], job[15], job[16],
          nowIsoValue, nowIsoValue,
        );
      }
      const insertPosting = db.prepare(
        'INSERT INTO job_postings (id, tenant_id, job_id, channel_id, status, url, note, published_at, last_sync_at, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)',
      );
      insertPosting.run('post-a-backend-site', 'tenant-a', 'job-a-backend', 'channel-tenant-a-site', 'published', null, '官网发布', nowIsoValue, nowIsoValue, nowIsoValue);
      insertPosting.run('post-a-backend-wechat', 'tenant-a', 'job-a-backend', 'channel-tenant-a-wechat', 'published', null, '微信公众号发布', nowIsoValue, nowIsoValue, nowIsoValue);
      insertPosting.run('post-b-ops-site', 'tenant-b', 'job-b-ops', 'channel-tenant-b-site', 'published', null, '官网发布', nowIsoValue, nowIsoValue, nowIsoValue);

      const insertCandidate = db.prepare(
        'INSERT INTO candidates (id, tenant_id, name, email, phone, source, resume_text, tags_json, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)',
      );
      insertCandidate.run('cand-a-linxia', 'tenant-a', '林夏', 'linxia@example.invalid', null, '官网', '5 年后端开发经验，熟悉分布式系统。', '[]', 'u-a-recruiter', nowIsoValue, nowIsoValue);
      insertCandidate.run('cand-a-chenyu', 'tenant-a', '陈屿', 'chenyu@example.invalid', null, 'BOSS直聘', '6 年后端经验，负责跨团队数据平台。', '[]', 'u-a-recruiter', nowIsoValue, nowIsoValue);
      insertCandidate.run('cand-a-heys', 'tenant-a', '何山', 'heshan@example.invalid', null, '内推', '7 年平台研发经验。', '[]', 'u-a-recruiter', nowIsoValue, nowIsoValue);
      insertCandidate.run('cand-b-luoning', 'tenant-b', '罗宁', 'luoning@example.invalid', null, '官网', '5 年门店运营经验。', '[]', 'u-b-admin', nowIsoValue, nowIsoValue);
      const insertApplication = db.prepare(
        'INSERT INTO applications (id, tenant_id, job_id, candidate_id, stage, source, notes, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)',
      );
      insertApplication.run('app-a-linxia', 'tenant-a', 'job-a-backend', 'cand-a-linxia', 'screening', '官网', null, 'u-a-recruiter', nowIsoValue, nowIsoValue);
      insertApplication.run('app-a-chenyu', 'tenant-a', 'job-a-backend', 'cand-a-chenyu', 'interview', 'BOSS直聘', null, 'u-a-recruiter', nowIsoValue, nowIsoValue);
      insertApplication.run('app-a-heys', 'tenant-a', 'job-a-backend', 'cand-a-heys', 'screening', '内推', null, 'u-a-recruiter', nowIsoValue, nowIsoValue);
      insertApplication.run('app-b-luoning', 'tenant-b', 'job-b-ops', 'cand-b-luoning', 'screening', '官网', null, 'u-b-admin', nowIsoValue, nowIsoValue);
    }
    const memoryCount = db.prepare('SELECT COUNT(*) AS n FROM hiring_memory').get().n;
    if (!memoryCount) {
      const insertMemory = db.prepare(
        'INSERT INTO hiring_memory (id, tenant_id, kind, title, content, source_type, source_id, active, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?,?,1,?,?,?)',
      );
      insertMemory.run('mem-a-tech', 'tenant-a', 'rubric_standard', '技术岗位评估标准', '技术岗位优先验证问题拆解、系统设计、主人翁意识与跨团队协作；每项必须有候选人原话证据。', 'rubric', 'rubric-a-tech', 'u-a-admin', nowIsoValue, nowIsoValue);
      insertMemory.run('mem-a-evidence', 'tenant-a', 'interview_principle', '证据优先原则', 'AI 只整理证据与缺口，不做录用/淘汰决定；所有评分必须人工复核。', 'system', null, 'u-a-admin', nowIsoValue, nowIsoValue);
      insertMemory.run('mem-b-service', 'tenant-b', 'rubric_standard', '门店运营评估标准', '门店岗位重点看客户导向、结果负责与协作推动。', 'rubric', 'rubric-b-sales', 'u-b-admin', nowIsoValue, nowIsoValue);
    }
    const usageCount = db.prepare("SELECT COUNT(*) AS n FROM usage_events WHERE metric = 'ai_hours'").get().n;
    if (!usageCount) {
      const insertUsage = db.prepare(
        `INSERT INTO usage_events (id, tenant_id, metric, quantity, unit, source, ref_type, ref_id, idempotency_key, billable, provider, provider_cost_usd, metadata_json, occurred_at)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
      );
      const usageSeeds = [
        ['tenant-a', 12.5, 'seed-demo-1', 6],
        ['tenant-a', 18.0, 'seed-demo-2', 5],
        ['tenant-a', 12.0, 'seed-demo-3', 4],
        ['tenant-b', 12.0, 'seed-demo-1', 6],
      ];
      for (const [tenantId, hours, key, daysAgo] of usageSeeds) {
        insertUsage.run(
          `usage-${tenantId}-${key}`,
          tenantId,
          'ai_hours',
          hours,
          'hour',
          'seed_demo',
          'session',
          null,
          `seed:${tenantId}:${key}`,
          1,
          'mock',
          0,
          JSON.stringify({ demo: true }),
          new Date(now.getTime() - daysAgo * 86_400_000).toISOString(),
        );
      }
    }
    db.exec('COMMIT');
  } catch (error) {
    db.exec('ROLLBACK');
    throw error;
  }
}

export function seedBase(db, { demoPassword = 'DemoPass123!' } = {}) {
  const now = new Date().toISOString();
  const count = db.prepare('SELECT COUNT(*) AS n FROM tenants').get().n;
  if (count > 0) return;
  const insertTenant = db.prepare('INSERT INTO tenants (id, name, slug, created_at) VALUES (?,?,?,?)');
  const insertUser = db.prepare(
    'INSERT INTO users (id, tenant_id, email, name, role, password_hash, active, created_at) VALUES (?,?,?,?,?,?,1,?)',
  );
  const insertRubric = db.prepare(
    'INSERT INTO rubrics (id, tenant_id, name, job_family, version, competencies_json, created_by, created_at) VALUES (?,?,?,?,?,?,?,?)',
  );
  db.exec('BEGIN');
  try {
    insertTenant.run('tenant-a', '星河科技', 'xinghe', now);
    insertTenant.run('tenant-b', '远山制造', 'yuanshan', now);
    const password = hashPassword(demoPassword);
    const users = [
      ['u-a-admin', 'tenant-a', 'admin@demo.local', '林一', 'admin'],
      ['u-a-recruiter', 'tenant-a', 'recruiter@demo.local', '周岚', 'recruiter'],
      ['u-a-interviewer', 'tenant-a', 'interviewer@demo.local', '陈默', 'interviewer'],
      ['u-a-observer', 'tenant-a', 'observer@demo.local', '赵宁', 'observer'],
      ['u-a-auditor', 'tenant-a', 'auditor@demo.local', '宋审', 'auditor'],
      ['u-b-admin', 'tenant-b', 'admin@other.local', '远山管理员', 'admin'],
      ['u-b-interviewer', 'tenant-b', 'interviewer@other.local', '何问', 'interviewer'],
    ];
    for (const [id, tenant, email, name, role] of users) {
      insertUser.run(id, tenant, email, name, role, password, now);
    }
    insertRubric.run(
      'rubric-a-general',
      'tenant-a',
      DEFAULT_RUBRIC.name,
      DEFAULT_RUBRIC.jobFamily,
      DEFAULT_RUBRIC.version,
      JSON.stringify(DEFAULT_RUBRIC.competencies),
      'u-a-admin',
      now,
    );
    insertRubric.run(
      'rubric-a-tech',
      'tenant-a',
      TECHNICAL_RUBRIC.name,
      TECHNICAL_RUBRIC.jobFamily,
      TECHNICAL_RUBRIC.version,
      JSON.stringify(TECHNICAL_RUBRIC.competencies),
      'u-a-admin',
      now,
    );
    insertRubric.run(
      'rubric-a-sales',
      'tenant-a',
      SALES_RUBRIC.name,
      SALES_RUBRIC.jobFamily,
      SALES_RUBRIC.version,
      JSON.stringify(SALES_RUBRIC.competencies),
      'u-a-admin',
      now,
    );
    insertRubric.run(
      'rubric-b-general',
      'tenant-b',
      DEFAULT_RUBRIC.name,
      DEFAULT_RUBRIC.jobFamily,
      DEFAULT_RUBRIC.version,
      JSON.stringify(DEFAULT_RUBRIC.competencies),
      'u-b-admin',
      now,
    );
    insertRubric.run(
      'rubric-b-sales',
      'tenant-b',
      SALES_RUBRIC.name,
      SALES_RUBRIC.jobFamily,
      SALES_RUBRIC.version,
      JSON.stringify(SALES_RUBRIC.competencies),
      'u-b-admin',
      now,
    );
    db.exec('COMMIT');
  } catch (error) {
    db.exec('ROLLBACK');
    throw error;
  }
}

export function createDb({ dataDir, demoPassword, seed = true } = {}) {
  if (!dataDir) throw new Error('dataDir is required');
  fs.mkdirSync(dataDir, { recursive: true });
  fs.mkdirSync(path.join(dataDir, 'uploads'), { recursive: true });
  const dbFile = path.join(dataDir, 'interviewos.db');
  const db = new DatabaseSync(dbFile);
  db.exec('PRAGMA journal_mode = WAL;');
  initSchema(db);
  if (seed) seedBase(db, { demoPassword });
  if (seed) seedPlatform(db, { demoPassword });
  return { db, dbFile };
}

export function newId(prefix = 'id') {
  return `${prefix}_${crypto.randomUUID()}`;
}
