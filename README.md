# InterviewOS · AI Hiring OS

**证据优先的 AI 招聘系统。**  
不是传统 ATS 的复刻，不是单点面试工具，也不是自动 AI 面试官；而是把 **AI Hiring Team（Agent 团队）、Hiring Brain（证据、模型与租户记忆）、Hiring Core（招聘主干）、管理与信任底座** 连成一个可执行系统。

> 本地 MVP。当前 ASR / LLM 默认 Mock；真实候选人使用前必须完成供应商配置、法务/安全评审与 DPA。文中“已实现”指本仓库代码可运行，不等于生产可上线。

## 产品架构

![InterviewOS 产品架构](docs/architecture/product-architecture.png)

- 源文件：[product-architecture.html](docs/architecture/product-architecture.html) · [product-architecture.png](docs/architecture/product-architecture.png)

**产品分层：**

1. **用户与场景**：候选人、用人经理、招聘官、面试官、租户管理员、平台管理员/审计员。
2. **AI Hiring Team**：Job Intake、Sourcing、Screening、Interview/Review、Recruiter/Copilot；每个 Agent 有输入、输出与人审边界。
3. **Hiring Brain**：模型路由、Evidence Engine、Rubric Scorer、Hiring Memory、Agent Runtime、评测与信任、人工最终判断。
4. **Hiring Core**：职位/审批 → 发布与渠道 → 申请与候选人 → 流程阶段 → 面试与排期 → 面试证据 → Offer → 入职/数据。
5. **管理与信任底座**：平台经营、租户管理、计量与额度、计费与账本、身份与权限、API/集成、审计、合规边界。

## 生产目标技术架构：Cell-based Service Mesh

> 当前仓库代码是本地单体 MVP；生产目标不是单体，而是 **Go + DDD + Cell-based Mesh 多租户服务架构**。设计见  
> [docs/architecture/mesh-service-architecture.md](docs/architecture/mesh-service-architecture.md)，目标图如下。

![生产目标技术架构：Cell-based Service Mesh](docs/architecture/mesh-service-architecture.png)

- 源文件：[mesh-service-architecture.html](docs/architecture/mesh-service-architecture.html) · [mesh-service-architecture.png](docs/architecture/mesh-service-architecture.png)
- **核心思路**：
  - **Cell 单元化**：独立入口、服务、数据库分片、队列、对象存储、GPU 与故障域；一个 Cell 故障不拖垮其他 Cell。
  - **零信任 Mesh**：Istio ambient（ztunnel 负责 L4 mTLS，waypoint 按需提供 L7）；SPIFFE 工作负载身份；默认拒绝；egress 白名单。
  - **分层租户隔离**：Standard = 共享表 + PostgreSQL RLS + 事务内租户上下文；Bridge = 独立 schema/database 或独立分片；Silo = 独立 Cell/集群/客户密钥。
  - **异步 AI 与媒体**：事务 outbox → Kafka → Temporal；长耗时 ASR/LLM/导出不占同步请求线程；租户公平队列与配额准入。
  - **租户上下文不可伪造**：只信签名 JWT/API Key 中的 active tenant；不信任 Header/URL；Mesh 只做服务间访问控制，资源授权在服务与数据库层再次校验。
  - **运行基线**：Kubernetes、托管 PostgreSQL、托管 Kafka、Temporal、对象存储 + KMS、OpenTelemetry、GitOps、Cell/租户灰度和 DR 演练。
  - **Go + DDD**：目标实现语言为 Go 1.22+；每个服务按 `transport → application → domain ← adapters` 分层，domain 不依赖框架/DB/LLM SDK；显式 UnitOfWork 与事务内 RLS 租户上下文；gRPC 内部、REST 外部；Kafka Outbox + Temporal。
- **隔离门禁**：跨租户 API/DB/缓存/队列/对象/向量/日志负向测试；单租户噪声压测；Cell/DB/Mesh 控制面故障演练；没有这些验证不接企业或敏感客户。
- **Go 后端当前进度**：`go/` 已落地 11 个 DDD 上下文（Identity、Tenant、Recruiting、Offer、Interview、Evidence、Agent、Audit、Billing、Hiring Memory、Notifications）、应用层用例、内存与真实 PostgreSQL 适配器、事务 Outbox（含持久化 PostgreSQL 实现与 dispatcher 角色）、审计链、HTTP REST 传输（`cmd/api`）与 PostgreSQL schema/RLS 迁移脚本；共 348 个 Go 测试（默认构建 29 个包全部通过；`-tags pgtest` 在真实 PostgreSQL 上 36 个包含测试的包全部通过）。真实 PG 已验证：RLS、事务局部租户上下文、审计只追加与并发链、角色边界、身份登录/scrypt、计费持久化、outbox 与请求级 UnitOfWork 原子性、平台管理控制台（租户管理 + 租户用量）、会话服务端吊销、API Key scope 强制与审计事件归属（user / api_key / system）、平台操作审计与 outbox 多 worker 认领/死信、Agent 配额闸门与模型用量计量、Model Gateway 端口与 OpenAI-compatible 适配器（未配置时显式 503，不伪造）、AI 评估同意闸门与撤回同意级联删除、就绪探针/请求 ID/panic 恢复/死信运维 API/优雅停机、登录失败限流锁定、Prometheus 指标（HTTP/事件/outbox/panic，端点鉴权）、职位暂停/恢复/关闭与 Offer 撤回/修改用例、过期会话/登录限流清理（专用维护角色与定时命令）、租户成员管理（改角色/停用/恢复）与身份事件入审计、面试转录持久化与引文核验闭环（转录版本化、撤回级联清理转录）、评分标准（Rubric）持久化/版本化与评分卡绑定真实版本、面试会话生命周期（拒绝同意/开始评审/完成/取消）与角色内容可见性、Hiring Memory（租户私有、人工维护，注入 Agent 提示词）、公开职位站与隐私同意门禁的公开投递（窄租户公开策略、同意记录、重复投递 409、candidate 归属审计）、候选人同意链接（公开令牌、候选人为 actor 的 grant/refuse/withdraw、窄令牌查找策略、旧链接轮换即失效）、通知本地发件箱与面试邀请跨上下文编排（申请→会话→同意链接→发件箱通知，同一租户事务提交，候选人邮箱与邀请链接不落审计元数据）、自建支付与账本（付款记录、部分退款上限、append-only 账本、付款意图确认同事务写入）、审计 CSV 导出（`/api/audit/export`，列序与 BOM 对齐 Node，导出自身入链）。Kafka、Temporal、完整 OIDC 实现仍为下一步。

## 当前本地 MVP 技术架构

![当前本地技术架构](docs/architecture/technical-architecture.png)

- 源文件：[technical-architecture.html](docs/architecture/technical-architecture.html) · [technical-architecture.png](docs/architecture/technical-architecture.png)
- **定位**：本地 MVP 参考实现，用于验证业务闭环与租户权限逻辑，不是生产部署形态。
- **技术栈**：Node.js 24、内置 `node:http`、内置 `node:sqlite`、原生 Vanilla SPA；零 npm 依赖，无构建步骤。
- **当前部署形态**：单进程 Node 服务 + SQLite + 本地文件；外部 AI / ATS 可 Mock、可接真实供应商；身份、招聘主页、通知、账本等可本地自建。
- **为什么不能直接上线**：单进程、SQLite、本地磁盘、无 Cell、无 RLS 强制、无租户级限流与公平队列、无生产 DR；对多租户客户必须按上面的目标架构迁移。

## 核心能力

### AI Hiring OS

- **AI Hiring Desk** `/ai-desk`：用一句话启动招聘；Job Intake Agent 生成职位、JD、Rubric、面试计划、渠道文案草稿，人批准后才创建职位。
- **AI Candidate Brief**：面试会话中生成摘要、逐字证据、缺口、建议追问；引文必须来自候选人转录，不做录用决定。
- **Screening Agent**：对申请整理匹配证据与缺口，不自动推进/淘汰。
- **Sourcing Agent**：只检索本租户人才库，不抓取外部来源；输出匹配理由、证据、缺口、触达草稿。
- **Hiring Memory**：公司 Rubric、面试标准、历史决策；租户私有，不跨租户训练。
- **Copilot**：本租户职位/申请/用量计数型问答，带 citations。
- **Agent runs**：每次 Agent 运行记录步骤、模型、tokens、成本与审计；Job Intake 可批准/拒绝。

### Hiring Core

- **职位/审批/发布**：JD、HC、薪酬范围、Rubric、审批、状态、发布前检查。
- **渠道**：官网/微信可连接；BOSS/猎聘/智联等需要客户企业账号与官方 API/合作，不会伪造连接。
- **候选人/申请/阶段**：新申请 → 初筛 → 面试中 → Offer → 已入职 / 已淘汰；来源追踪；重复申请保护。
- **人才库**：本租户人才池；手动添加或 ATS 导入。
- **面试安排**：提案 → 确认生成真实面试会话 + 候选人同意链接。
- **Offer**：草稿 → 待审批 → 已批准 → 已发送 → 接受/拒绝/撤回；接受才进入已入职。
- **通知发件箱**：本地 outbox；面试邀请、同意链接；不实际发送邮件/短信。
- **ATS**：Greenhouse（OAuth2）、Ashby（Basic API Key）、Moka（Basic，路径由 Moka CSM 提供）的职位只读同步与候选人导入；缺配置明确 503。

### Evidence Core

- **面试会话**：手动创建、租户隔离、按角色可见；视频/现场；电话桥当前明确拒绝。
- **候选人知情与同意**：公开同意链接；分目的授权（录制 / 转写 / AI 评估）；不预勾选；拒绝进入无 AI 手动模式；撤回会删除音频、转录与评分卡。
- **评分标准**：创建、版本化、能力项/关键词/1–5 分行为锚点；旧会话引用旧版本。
- **采集与转录**：本地落盘；Mock 演示转录；ASR 支持 OpenAI-compatible、Deepgram；失败状态保留并可重试。
- **证据化评分卡**：AI 只输出草稿；证据引文/时间戳/置信度；不输出录用或淘汰建议。
- **人工复核**：逐项评分、说明、人工证据引文、复核确认；全部确认后才能提交；提交后不可修改。
- **审计与导出**：同意、会话、音频、转录、评估、Agent、支付、订阅、导出均写入只追加审计；支持筛选/CSV 导出。
- **数据边界**：租户隔离；面试官仅见自己参与场次；观察员仅见授权场次；审计员只读审计；管理员/招聘官可见本租户。

### 管理、计费与信任

- **平台经营**：租户、套餐与订阅、用量与额度、账单与收款、平台审计；平台管理员不读候选人内容。
- **租户管理**：成员与角色、企业设置、用量、账单、身份与目录、审计导出。
- **计量**：AI 小时 = 处理音频分钟 / 60；ASR 分钟、LLM tokens 为内部成本口径；AI 小时按套餐额度累计。
- **限额**：`soft` 继续但预警；`hard` 额度耗尽阻止 AI 操作并返回 `402 AI_QUOTA_EXCEEDED`。
- **计费**：周期费用 = 月摊套餐 + AI 小时超额；发票、付款意图、收款、退款、账本；当前没有接第三方支付网关/税控发票。
- **身份**：Cookie session；TOTP MFA；带 scope 的 API Key；自建 OIDC 授权码（`id_token`/JWKS 仍为占位）；SCIM-like Users 目录。
- **审计**：SQLite 触发器禁止修改/删除审计；审计页支持动作/实体筛选与 CSV 导出。

## 角色与权限

| 角色 | 能力 |
|---|---|
| 平台管理员 | 平台经营、租户用量/套餐、账单与收款、平台审计；只能访问平台口径，不读候选人内容 |
| 租户管理员 | 成员/角色、企业设置、用量/账单、身份与目录、审计；可创建/审批职位、管理招聘流程 |
| 招聘官 Recruiter | AI Hiring Desk、职位/发布、人才库/寻源、筛选、排期、Offer、面试复核、用量/账单查看 |
| 面试官 Interviewer | 查看自己参与的面试、使用 Candidate Brief、人工复核；不能创建面试、不能看企业设置 |
| 观察员 Observer | 仅看被逐场授权的面试；不能创建/修改/导出/看设置 |
| 审计员 Auditor | 只读审计日志与审计导出；不能看面试内容 |
| 候选人 | 公开职位申请、面试同意/拒绝/撤回；无需登录 |

## 端到端流程

```text
公开招聘主页 /careers
  → 候选人投递（隐私告知必须勾选）
  → 招聘官在职位候选人流程看到申请
  → Screening Agent 给出匹配/缺口（人工判断）
  → 面试安排提案 → 确认生成面试会话 + 同意链接
  → 候选人分目的同意/拒绝/撤回
  → 上传音频或演示转录
  → 证据化评分草稿
  → Candidate Brief（证据/缺口/追问）
  → 人工逐项复核 → 提交评分卡
  → Offer 草案 → 提交审批 → 批准 → 发送 → 接受/拒绝
  → 审计、用量、账单、平台经营
```

AI 的角色：**做工作、给依据、可审计**。人的角色：**最终判断**。AI 不自动录用/淘汰；发布、Offer、对外发送必须人批准。

## 代码结构

```text
interviewos/
├─ src/
│  ├─ server.js              # HTTP 服务、路由、鉴权、静态资源、错误边界
│  ├─ services.js            # Evidence Core：会话/同意/转录/评估/审计
│  ├─ recruiting.js          # 职位/渠道/候选人/申请/流程
│  ├─ ai.js                  # Job Intake / Candidate Brief / Screening / Copilot
│  ├─ sourcing.js            # 本租户人才库 + Sourcing Agent
│  ├─ offers.js              # Offer 状态机、面试排期提案
│  ├─ usageStore.js          # 用量事件与 AI 小时记录
│  ├─ usageView.js           # 套餐/订阅/用量视图/平台经营
│  ├─ usage.js               # 用量模块导出
│  ├─ credits.js             # 周期账单、发票、收款、收入、限额策略
│  ├─ quota.js               # AI 配额硬/软限断言
│  ├─ authExtras.js          # MFA、API Key、SSO 配置意图
│  ├─ totp.js                # TOTP
│  ├─ selfHosted.js          # 公开 careers、自建 OIDC、SCIM-like、账本、outbox
│  ├─ atsConnectors.js       # Greenhouse / Ashby / Moka 同步与导入
│  ├─ providers.js           # ASR / LLM / Agent prompt 适配
│  ├─ config.js              # 环境配置
│  ├─ db.js                  # SQLite schema、seed、平台种子
│  ├─ security.js            # scrypt、token、哈希
│  └─ retention.js           # 过期数据清理
├─ public/
│  ├─ index.html
│  ├─ app.js                 # SPA 视图、路由、表单、交互
│  └─ styles.css
├─ test/                     # Node 内置测试
├─ scripts/                  # seed、角色评审、UI E2E、辅助脚本
├─ fixtures/                 # Mock 转录 fixture
├─ docs/
│  ├─ CONFIGURATION.md       # 外部服务/配置清单
│  ├─ architecture/          # 产品/技术架构图与源文件
│  ├─ STAGE1_REVIEW.md
│  ├─ STAGE2_REVIEW.md
│  ├─ STAGE3_V3_IMPLEMENTATION.md
│  ├─ STAGE4_V3_COMPLETE.md
│  └─ STAGE5_SELF_HOSTED.md
├─ .env.example
├─ .gitignore
└─ package.json
```

## 数据与存储

- **SQLite**：`data/interviewos.db`；WAL；外键开启；单机文件。
- **本地文件**：`data/uploads/<sessionId>/`；临时上传 `data/tmp/`。
- **核心表**：`sessions`、`consents`、`audio_assets`、`transcripts`、`segments`、`evaluations`、`evaluation_items`、`evaluation_revisions`、`audit_logs`。
- **招聘表**：`jobs`、`job_postings`、`channels`、`candidates`、`applications`、`offers`、`interview_proposals`、`talent_pool`。
- **平台表**：`plans`、`subscriptions`、`usage_events`、`invoices`、`invoice_lines`、`agent_runs`、`hiring_memory`、`api_keys`、`tenant_settings`。
- **身份表**：`users`（含平台管理员、MFA）、`auth_sessions`、`oidc_clients`、`oidc_codes`、`scim_tokens`。
- **账本/通知**：`payment_intents`、`payments`、`refunds`、`ledger_entries`、`notifications`、`applicant_consents`。
- **生产替换方向**：PostgreSQL + 对象存储 + 迁移脚本；当前未实施。

## 配置

完整配置清单与官方接口说明见 [docs/CONFIGURATION.md](docs/CONFIGURATION.md)。不要提交真实 `.env`、密钥、候选人音频或 DPA 受限数据。

### ASR / LLM

```dotenv
# 本地默认 Mock
ASR_PROVIDER=mock
LLM_PROVIDER=mock

# OpenAI-compatible
ASR_PROVIDER=openai
ASR_BASE_URL=
ASR_API_KEY=
ASR_MODEL=

LLM_PROVIDER=openai
LLM_BASE_URL=
LLM_API_KEY=
LLM_MODEL=

# 模型路由（可选）
LLM_MODEL_ORCHESTRATOR=
LLM_MODEL_EVIDENCE=
LLM_MODEL_AGENTS=
LLM_MAX_TOKENS=
```

- Mock 可用于完整流程演示，但不代表真实识别/评估质量。
- 真实 ASR 支持 OpenAI-compatible 与 Deepgram；真实 LLM 支持 OpenAI-compatible。
- 没有密钥时，真实供应商调用失败会明确暴露，不会静默降级成 Mock。

### ATS（可选）

```dotenv
# Greenhouse OAuth2 client credentials
GREENHOUSE_BASE_URL=https://harvest.greenhouse.io
GREENHOUSE_AUTH_URL=https://auth.greenhouse.io
GREENHOUSE_CLIENT_ID=
GREENHOUSE_CLIENT_SECRET=
GREENHOUSE_USER_ID=

# Ashby Basic API Key
ASHBY_BASE_URL=https://api.ashbyhq.com
ASHBY_API_KEY=

# Moka：路径由 Moka CSM 提供，不猜测
MOKA_BASE_URL=
MOKA_API_KEY=
MOKA_JOBS_PATH=
MOKA_CANDIDATES_PATH=
```

## 本地运行

环境要求：Node.js **>=22.5**（使用内置 `node:sqlite`）。

```powershell
cd interviewos
Copy-Item .env.example .env
npm test
npm start
```

打开 `http://127.0.0.1:3000`。默认 Mock 可跑通完整流程；本地演示账号由 seed 写入，密码由 `DEMO_PASSWORD` 设置。演示账号只用于本地验证，不要在生产使用。

### 一条演示流程

1. 用招聘官登录，进入 AI Hiring Desk，生成招聘方案并批准为职位草稿。
2. 审批职位 → 发布到官网/微信 → 查看候选人流程。
3. 打开公开 `/careers`，提交申请；招聘官能看到来源为 careers_page 的申请。
4. 在候选人行生成“面试邀请”，获得同意链接；或创建 Offer 草稿并走审批。
5. 候选人打开同意链接，分目的同意 / 拒绝 / 撤回。
6. 上传音频或使用演示转录 → 生成证据评分草稿 → 人工复核 → 提交。
7. 打开 Candidate Brief；查看 Agent runs、审计、租户用量/账单。
8. 平台管理员查看平台经营、平台账单、平台审计。

## 公开页面与自建能力

- `/careers`：公开在招职位列表。
- `/careers/:tenantSlug/jobs/:id`：职位详情与投递；必须同意隐私告知。
- `/consent/:token`：候选人同意、拒绝、撤回。
- `/ai-desk`：AI Hiring Desk。
- `/jobs`、`/jobs/:id`：职位与候选人流程。
- `/talent`：本租户人才库。
- `/interview-proposals`：面试安排提案。
- `/offers`、`/offers/:id`：Offer。
- `/billing`：租户费用与发票。
- `/settings`：限额策略、SSO 配置意图、API Key、MFA（仅租户管理员）。
- `/identity`：自建 OIDC client、SCIM token（仅租户管理员）。
- `/notifications`：本地通知发件箱。
- `/platform`、`/platform/billing`、`/platform/audit`：平台经营/账单/审计。

## 测试与自检

```powershell
npm test
```

自动化测试覆盖：登录/未认证、同意与撤回、音频/转录/评估/复核/提交、证据引文校验、租户隔离、角色权限、Rubric 版本、失败重试、审计只追加、保留清理、ASR/LLM 契约、平台经营、招聘核心、Agent、额度软/硬停、账单、MFA、API Key、自建 OIDC/SCIM、支付账本、通知 outbox 等。

辅助脚本（需本机 Edge headless + CDP 端口）：

```powershell
node scripts/role-review.mjs
node scripts/ui-ai-hiring.mjs
node scripts/ui-v3-extended.mjs
node scripts/ui-selfhosted.mjs
```

## 能力边界（明确未完成）

- 真实 OIDC：授权码流已实现；`id_token` 为占位，JWKS 为空，未对接外部 IdP。
- SCIM：仅 Users 列表/创建，不是完整协议。
- 支付：自建付款意图/收款/退款/账本；没有真实银行/支付网关/税控发票。
- 通知：本地 outbox；不实际投递邮件/短信。
- 招聘平台：BOSS/猎聘/智联真实发布仍需客户企业账号与官方 API/合作。
- 专用模型：当前是 LLM + 规则/适配层；没有独立训练/部署的专用模型。
- 生产化：SQLite/本地文件、无分布式部署、无数据驻留/生产备份、无速率限制、无完整 SSO 生产联调。
- 设备/电话桥：未实现。
- 合规：DPIA/等保/生成式 AI 合规需法务/安全评估，不能由代码替代。

## 安全与数据边界

- 真实密钥只放 `.env` 或密钥管理；不要提交到仓库。
- 默认只监听 `127.0.0.1`；生产需 HTTPS、`SECURE_COOKIES=true`、关闭演示端点。
- 协议与合规：CSP、`X-Frame-Options`、`nosniff`；审计只追加；租户隔离；候选人同意可撤回并删除内容。
- 不要把 Mock 转录/评分当作真实识别/评估结果。
- 不要把真实候选人音频/个人数据提交到仓库或公开示例。

## 相关文档

- [配置清单](docs/CONFIGURATION.md)
- [产品架构图说明](docs/architecture/README.md)
- [阶段评审 1](docs/STAGE1_REVIEW.md)
- [阶段评审 2](docs/STAGE2_REVIEW.md)
- [v3.0 实现记录](docs/STAGE3_V3_IMPLEMENTATION.md)
- [v3.0 剩余模块](docs/STAGE4_V3_COMPLETE.md)
- [自建能力与端到端验证](docs/STAGE5_SELF_HOSTED.md)
