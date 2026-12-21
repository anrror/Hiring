-- Commercial plan catalog and the one-active-subscription invariant.
--
-- The Billing domain already modelled Plan and Subscription, but there was no
-- plan catalog at all: CreateSubscription accepted any caller-supplied plan_id
-- ("plan_pro" in tests) so a tenant could subscribe to a plan that does not
-- exist, and a tenant could accumulate several active subscriptions. The Node
-- product keeps a platform plan catalog and one subscription row per tenant.
--
-- plans is a global catalog (not tenant data): every tenant reads the same
-- price list, only migrations write it. ios_app gets SELECT only. RLS is not
-- enabled for this table because it is intentionally visible to every tenant.
--
-- Subscriptions keep history (cancelled rows stay for audit), so the
-- one-active rule is a partial unique index rather than a primary key.
--
-- Invoice periods are unique per tenant so the period invoice is idempotent
-- under concurrent generation.

BEGIN;

CREATE TABLE IF NOT EXISTS plans (
  id          TEXT PRIMARY KEY,
  code        TEXT NOT NULL UNIQUE,
  name        TEXT NOT NULL,
  price_fen   BIGINT NOT NULL CHECK (price_fen >= 0),
  seats       INTEGER NOT NULL CHECK (seats > 0),
  ai_hours    INTEGER NOT NULL CHECK (ai_hours >= 0),
  active_jobs INTEGER NOT NULL DEFAULT 0,
  channels    INTEGER NOT NULL DEFAULT 0,
  features    JSONB NOT NULL DEFAULT '[]',
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO plans (id, code, name, price_fen, seats, ai_hours, active_jobs, channels, features) VALUES
  ('plan-ai-team', 'ai-team', 'AI Hiring OS · Team', 3980000, 10, 300, 0, 2,
   '["AI Hiring Desk","Job Intake Agent","Candidate Brief","Hiring Memory","2 个 ATS 接入"]'::jsonb),
  ('plan-ai-business', 'ai-business', 'AI Hiring OS · Business', 9980000, 25, 1000, 0, 5,
   '["Team 全部能力","多团队","SSO 预留","审计导出","优先支持"]'::jsonb),
  ('plan-ai-enterprise', 'ai-enterprise', 'AI Hiring OS · Enterprise', 25000000, 50, 3000, 0, 99,
   '["Business 全部能力","租户私有模型适配","数据驻留","专属 CSM/SLA"]'::jsonb),
  ('plan-suite-starter', 'suite-starter', 'Recruiting Suite · Starter', 1980000, 5, 100, 10, 2,
   '["职位/发布/流程","官网+微信+2 渠道","面试证据","3 个 Rubric"]'::jsonb),
  ('plan-suite-team', 'suite-team', 'Recruiting Suite · Team', 6980000, 15, 500, 30, 5,
   '["Starter 全部能力","Offer/审批","面试安排","工作流"]'::jsonb),
  ('plan-suite-business', 'suite-business', 'Recruiting Suite · Business', 16980000, 40, 2000, 0, 10,
   '["Team 全部能力","SSO/SCIM 预留","审计导出","招聘数据"]'::jsonb),
  ('plan-suite-enterprise', 'suite-enterprise', 'Recruiting Suite · Enterprise', 40000000, 100, 5000, 0, 99,
   '["Business 全部能力","数据驻留","API/CSM/SLA"]'::jsonb)
ON CONFLICT (id) DO NOTHING;

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT ON plans TO ios_app;
  END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS uq_subscriptions_active_tenant
  ON subscriptions (tenant_id) WHERE status = 'active';

CREATE UNIQUE INDEX IF NOT EXISTS uq_invoices_tenant_period
  ON invoices (tenant_id, period_start, period_end);

COMMIT;
