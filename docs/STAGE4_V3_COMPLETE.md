# Stage 4 — v3.0 AI Hiring OS 剩余可执行模块


本次补齐了上一阶段列为“未完成”的模块，并保持无凭据外部项不伪造。仍然不是生产系统（SQLite/本地文件/无真实支付网关/无真实 OIDC 登录/专用模型未训练）。

## 已新增

### 1. Sourcing Agent + 人才库
- `talent_pool` 表、`/api/talent`（列/建）、`/api/jobs/:id/source`。
- Sourcing Agent 只检索**本租户人才库**；输出匹配理由、证据、缺口、触达草稿。
- 不抓取外部来源、不自动联系候选人；写 `agent_runs` 与审计。
- 职位详情页有“AI 寻源（人才库）”。

### 2. Offer 审批与状态机
- `offers` 表；草案 → 待审批 → 已批准 → 已发送 → 接受/拒绝/撤回。
- 只有 draft/pending 可编辑；`accept` 才把申请推进到已入职；`decline` 淘汰。
- 页面：`/offers`、`/offers/:id`；API：`/api/offers`、`/api/offers/:id/*`。

### 3. 面试安排
- `interview_proposals` 表；`/api/interview-proposals`、`:id/confirm`。
- 确认后生成真实面试会话（含候选人同意链接），面试官能看到该场次。
- 页面：`/interview-proposals`。

### 4. ATS 候选人导入
- `POST /api/ats/{greenhouse|ashby|moka}/candidates/import`。
- Greenhouse 用 `/v3/candidates`；Ashby 用 `candidate.list`；Moka 用 `MOKA_CANDIDATES_PATH`（无该路径返回 503）。
- 只导入到本租户人才库，不自动联系/录用。

### 5. 账单、发票、收款、收入
- `invoices` / `invoice_lines`；周期费用 = 月摊套餐 + AI 小时超额（¥120/小时）。
- 平台管理员：`/platform/billing` 生成当前周期发票、标记收款、查看收入汇总。
- 租户：`/billing` 查看费用明细、预计含税、已开发票。
- **没有接支付网关/税控发票**；标记收款是人工操作并留审计。

### 6. 额度硬停
- `tenant_settings.quota_enforcement`：`soft`（软提示）或 `hard`（额度耗尽时阻止 AI 操作，返回 402 `AI_QUOTA_EXCEEDED`）。
- 仅租户 admin 可改设置； recruiter 不可改。
- 额度检查用于真实转写、演示转写、评估；硬停时不会写入用量。

### 7. MFA
- TOTP（Authenticator）；`/api/auth/mfa/begin|confirm|disable`，登录需要 `mfa_code`。
- 启用后密码登录会返回 `MFA_REQUIRED`；演示账号默认未启用。

### 8. API Keys
- `api_keys` 表；创建时返回一次明文 `ios_...`，服务端只存哈希。
- Bearer 认证；scope：`jobs:read|write`、`applications:read|write`、`offers:read|write`、`audit:read`。
- 只开放业务只读/写入路径，平台/设置/身份接口拒绝；撤销后 401。

### 9. 企业设置与 SSO 配置意图
- `/settings`（仅租户 admin）：限额策略、SSO 配置意图、API Keys、MFA。
- `/api/sso` 只保存 provider/issuer/client_id 意图；没有 client secret 时显示未配置；**没有真实 OIDC 登录/SCIM**。

### 10. 模型路由
- `LLM_MODEL_ORCHESTRATOR`、`LLM_MODEL_EVIDENCE`、`LLM_MODEL_AGENTS`、`LLM_MAX_TOKENS`。
- `/api/model-routing` 返回当前路由；Mock 下不调用外部。
- Job Intake 使用 orchestrator、Candidate Brief 使用 evidence、Screening/Sourcing 使用 agents；每次 Agent 的 token 写入 `usage_events`（内部成本口径）。
- Agent 调用受 AI 小时额度检查（soft/hard）；hard 额度耗尽时返回 402。
- 专用模型仍是规则/适配层；未训练独立模型。

## 测试

- `node --test test/*.test.js` → **33/33 通过**。
- 新增 `test/hiring2.test.js`：Sourcing、Offer、排期、账单/发票/收款、额度软硬、MFA、API Key、SSO 配置、ATS 候选人导入。
- UI 检查脚本：
  - `scripts/ui-ai-hiring.mjs`（平台经营/租户/AI Desk/职位/用量/Memory/审计）→ 控制台 0 错误。
  - `scripts/ui-v3-extended.mjs`（人才库/Offer/排期/账单/设置/Sourcing/平台账单/面试官拒绝设置）→ 控制台 0 错误。
- 截图：`data/screenshots/31`–`46`。

## 仍未完成 / 非代码可替代

| 项 | 原因 |
|---|---|
| 真实 OIDC 登录/SCIM | 需要企业 IdP/测试租户与合同 |
| 支付网关 / 税控发票 | 需要支付/财务供应商与合规 |
| 招聘平台（BOSS/猎聘/智联）发布/回收 | 需要客户企业账号与官方 API/合作 |
| 独立专用模型（ASR/Evidence/Rubric）训练 | 需要标注数据/算力/评测；当前是规则+LLM 适配层 |
| 生产级数据库/对象存储/数据驻留 | 当前 SQLite/本地文件 |
| 真实 LLM/ASR 质量验证 | 需要密钥与真实数据条款 |
| 电话桥/设备/日历 | 明确后置 |
