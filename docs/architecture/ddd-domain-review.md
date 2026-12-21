# DDD 领域模型设计评审与优化记录

> 范围：Go 目标架构下 Interview、Identity、Tenant、Recruiting、Offer、Evidence、Agent、Audit、Billing/Metering 九个上下文的领域模型。  
> 评审视角：高级架构师 + 高级技术专家 + 高级测试专家。  
> 结论：领域模型 v2 达到 86/100，可用于进入领域间编排与集成调试；生产化仍受基础设施与外部能力约束，不在此分数内。

---

## 1. 第一轮模型（v1）自评：74/100

初始骨架只有 Interview 聚合的最小切片，其余上下文尚为空白。按维度自评：

| 维度 | 得分 | 主要问题 |
|---|---:|---|
| 领域边界与聚合 | 15/20 | 仅 Interview `Session`；Recruiting、Offer、Evidence、Agent、Billing 缺失；凭证与租户概念未归位 |
| 不变式与状态机 | 14/20 | Session 状态转移是硬编码 map，缺 Consent 的用途级授权语义；无 optimistic lock；Job/Application/Offer 无状态机 |
| 租户与安全 | 17/20 | 有 tenant context 与 Guard，但 Principal 无平台管理员区分；领域内未防止跨租户候选引用 |
| 事件与一致性 | 12/20 | 无领域事件、无事件总线、无 outbox 语义；应用层直接写仓储 |
| 错误与契约 | 10/20 | 领域错误混用，应用层返回裸 `ErrForbidden`/`ErrInvalid`；无稳定错误码 |
| 可测试性 | 6/20 | 时间/ID 硬编码，测试覆盖有限，无乐观锁测试 |

主要缺陷：

1. **状态机太弱**：`Session.Transition` 只是通用转移；候选用途级同意、拒绝后的手动模式、完成后不可撤回等业务规则都没有建模。
2. **缺多数上下文**：无法验证 Recruiting/Offer/Evidence/Agent/Billing 之间的协作语义。
3. **租户隔离只在入口**：领域内 `CandidateRef` 有租户，但缺少“跨租户不可能构造”的系统性保证；Principal 没有平台管理员/多租户成员区分。
4. **没有领域事件**：后续 outbox/Kafka/工作流没有落点。
5. **无并发控制**：并发修改同一聚合无法检测。
6. **错误契约不稳定**：transport 无法根据稳定错误码做映射。
7. **审计不可用于测试**：缺不可变与链式校验。

---

## 2. 第二轮模型（v2）设计与优化

### 2.1 平台内核

- **Tenant 上下文**：`Tenant` 聚合、`IsolationTier`（pooled/bridge/silo）、状态机（active/suspended/closed）、Cell 放置；租户状态不在领域外“顺手改字段”。
- **Auth Principal**：`UserID`、`TenantID`、`Membership`、`Role`、`PlatformAdmin`、`Scopes`；明确平台管理员不是租户成员，不能走租户用例（由 Guard 强制）。
- **Guard**：统一认证/租户/角色检查，缺认证返回 401、缺租户上下文返回内部错误并失败关闭、租户不匹配返回 403。
- **apperr**：稳定错误码 + HTTP 状态 + 内部 cause；transport 只做映射。
- **ddd.Aggregate**：版本号 + 领域事件收集，支持 optimistic lock 和 outbox 前置。
- **events.Bus**：内存同步实现用于模块化单体；生产替换为 outbox + Kafka，接口不变。
- **clock**：时间注入，领域/用例可确定性测试。
- **idgen**：服务端随机 ID，不依赖时间序列。

### 2.2 各上下文最终模型

| 上下文 | 聚合根 | 关键值对象 | 关键规则 / 状态机 |
|---|---|---|---|
| Identity | User、Membership、APIKey、AuthSession | Role、Scope | 邮箱校验、角色白名单、API Key 哈希+前缀+过期+撤销、TOTP 启用/禁用、成员 per-tenant |
| Tenant | Tenant | IsolationTier、Status | slug、region、cell 分配；active→suspended→active；closed 不可重开；silo 需独立 cell |
| Recruiting | Job、Candidate、Application、Offer | Stage、JobStatus | Job：draft→pending→approved→recruiting；发布前必须有 JD+Rubric；Application：new→screening→interview→offer→hired/rejected；Offer：draft→pending→approved→sent→accepted/declined/withdrawn；**审批人不能是草稿创建人+提交人** |
| Interview | Session | CandidateRef、Consent、ConsentScope、Observer | created→consented→in_review→completed/cancelled；分目的同意；无录制同意不可同意；拒绝→手动模式；完成后禁止撤回同意；观察员逐场授权 |
| Evidence | Evaluation | EvidenceItem、EvidenceQuote、EvaluationItem | AI 只能附加草稿、不能设最终分；逐项人工复核+评分 1..5；逐字引文校验；全部复核才可提交；提交后不可改 |
| Agent | AgentRun | AgentKind、Step | running→completed/failed；需要审批的 run 由不同人批准/拒绝；不自动批准 |
| Audit | Entry | ActorType | 只追加；无 mutate 方法；tenant 链式 hash 结构校验 |
| Billing | Subscription、Invoice、PaymentIntent、Refund | InvoiceLine、UsageEvent | 金额用分；税基计算；付款金额必须等于发票；退款不超过付款；订阅周期校验 |
| Metering | UsageEvent | UsageMetric | 幂等 key 必填；非负；指标白名单 |

### 2.3 设计要点

- **同意不是布尔值**：`Consent` 显式区分 state 与 scopes；`GrantConsent` 必须在创建 Session 之后，且只有 recording 才能进入 AI 流程；`DeclineConsent` 自动 manual mode。
- **AI 边界写进领域**：Evidence 的 AI 方法只设置 `AIItems/AIScore/AIComment`，不设置 `Score`/`Reviewed`；`Submit` 强制人工复核。
- **人工审批写进领域**：Offer.Approve 拒绝“创建人=提交人=审批人”的自批；AgentRun.Approve 拒绝同人批准，并禁止自动批准无需审批的 run。
- **跨租户不可能**：`CandidateRef` 携带 tenant，`NewSession` 校验一致；tenant 参数由 context 派生，API 无 tenant 入参；Guard 校验 principal/tenant 一致且禁止平台管理员走租户用例。
- **金额用最小货币单位**：Invoice 用分，tax 用 basis point，舍入明确（half-up）；避免浮点金额聚合误差。
- **不可变历史**：Rubric 版本追加不修改；Evaluation 提交后不可改；AgentRun 批准后不可改；Audit 无 mutator。
- **领域纯度**：以上领域包 import 检查只依赖标准库和 `platform/ddd`、`platform/idgen`，不含 HTTP/SQL/Kafka/LLM。

---

## 3. v2 评分（高级技术专家视角）

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 九个上下文边界清楚，聚合根选择合理；极少跨聚合事务 |
| 不变式与状态机 | 18/20 | 状态机覆盖核心流程；Offer 自批、手动模式、AI 草稿、逐字引文均建模 |
| 租户与安全 | 18/20 | Principal/Guard/Context 一致；跨租户构造在领域被拒；平台管理员隔离 |
| 事件与一致性 | 16/20 | 聚合事件 + Bus；出站 outbox 真实实现留给 adapter，尚不是持久化事件 |
| 错误与契约 | 17/20 | 稳定错误码、transport 映射、领域错误分类；部分 adapter 映射尚未写 |
| 可测试性 | 17/20 | 时钟/ID 注入；领域测试较多；缺少 race/fuzz 与数据库适配器测试 |
| 工程/可维护性 | 16/20 | 小文件清晰、注释解释 why；部分 DTO/输入结构还需按用例完善 |
| **总分** | **86/100** | 可用于进入阶段 2（领域间编排） |

剩余风险（不阻塞进入编排，但需在后续阶段处理）：

1. 当前只有 Interview 的 application 层；其余上下文的用例、仓储适配器、事务 UnitOfWork 尚未实现。
2. ~~Offer bonus 类型不统一~~：**已修**。`Offer.bonus`、`NewOffer`、`Update`、`Bonus()` 与 `RehydrateOffer` 统一为 `int`（奖金月数 0..12）；不再使用浮点表示月数。
3. `Interview.WithdrawConsent` 之后级联删除音频/转录/证据由事件消费者完成；消费者尚未实现，当前仅发出 `interview.consent_withdrawn`。
4. AgentRun 的 `outputJSON` 直接存 JSON 文本属于 MVP 形态；生产应存引用 + 可校验内容，且不得存原始音频/转录全文。
5. 跨租户负向测试目前覆盖领域与 Interview 应用层；需扩展到每个应用层和 PostgreSQL RLS 适配器。

自评结论：**v2 达到进入下一步的准入线 85/100；但“完美”不存在，下一步通过领域间编排与集成测试继续发现并修复问题。**

---

## 4. 阶段 2：领域间编排与调试计划

按以下顺序实现应用层、内存/PostgreSQL 适配器与跨上下文事件，并以测试驱动：

1. **Recruiting → Interview**：批准/发布职位 → 创建候选人/申请 → 面试邀请创建 Session（带 Job/Candidate 引用），验证跨租户与重复申请。
2. **Interview → Evidence**：同意后创建 AI 评估草稿；同意撤回删除证据/音频派生数据（先内存适配器，后 PostgreSQL）。
3. **Recruiting/Application → Offer**：Offer 创建、提交、审批、发送、接受/拒绝；接受触发 Application→hired；验证审批人不等于提交人。
4. **Agent → Recruiting/Evidence**：AgentRun 创建/完成/审批；检查 AI 绝不自动推进 Application/提交评分。
5. **Identity/Tenant → 全部用例**：Guard、成员角色、平台管理员隔离、quota 检查。
6. **Metering/Billing → AI 用例**：AI 小时/ASR 分钟/Token 记录；额度 soft/hard；硬额度返回 402。
7. **Audit → 全部用例**：每个状态变更产生只追加审计；验证链式 hash 与租户隔离。
8. **全局集成调试**：启动 Go HTTP API，端到端跑公开投递→筛选→面试同意→转录→证据→复核→Offer→审计；再跑跨租户与并发压测；修复所有失败。

### 4.1 集成分层与验收

- 领域测试：全部通过（当前 9 个上下文已覆盖主要状态机）。
- 应用测试：每个用例至少一条成功 + 权限拒绝 + 租户隔离 + 错误路径。
- 适配器测试：内存适配器全绿；PostgreSQL 适配器在可用时跑（当前环境 Go 1.19、无 PG 实例，先以内存/接口契约测试）。
- 全局测试：Go API 端到端 + Node 旧系统不回归。

### 4.2 门禁

- 任何用例必须显式使用 `auth.Guard`，不得直接读 tenant 入参。
- 所有聚合写入前必须检查 owner/tenant；仓储必须像 RLS 一样返回 not found。
- 每个状态变更必须有领域事件；应用层负责发布并审计。
- 金额、税、配额不得用浮点；当前 Billing 用分与 basis point，后续 adapter 需保持一致。

---

## 4.3 阶段 2 实施结果（领域间编排与调试）

已在 `go/` 落地并验证以下链路：

- **Identity**：`BootstrapTenant` → `Login`（密码校验、租户成员校验）→ 会话令牌绑定租户（`AuthSession.tenantID`，认证时按令牌取租户，不接受请求 Header 的租户）→ `AuthenticateAsTenant` → `CreateAPIKey` / `AuthenticateAPIKey` / `RevokeAPIKey`（按 ID 查找 + 租户校验）。开发期哈希器已明确标记为**不可用于生产**，生产需换 scrypt/argon2id。
- **Recruiting**：Job 创建 → 提交审批 → 管理员批准 → 发布（需 JD + Rubric）；候选人/申请创建；阶段流转；Offer 创建 → 提交 → 管理员审批 → 发送 → 接受/拒绝。**接受 Offer 通过跨聚合反应把 Application 推进到 hired**，并强制 Application 必须先处于 offer 阶段，否则拒绝而不是静默跳级。
- **Interview ⇄ Evidence**：会话创建 → 分目的同意 → 创建评估草稿 → AI 草稿（逐字引文校验）→ 人工逐项复核 → 全部复核后提交。观察员逐场授权。撤回同意会发 `interview.consent_withdrawn` 事件。
- **Agent**：Run 创建 → 完成 → 审批/拒绝；审批人必须与发起人不同；无需审批的 Run 不能被“批准”。
- **Audit**：通配订阅器将各上下文领域事件写入只追加审计链（按租户串联 SHA-256 prev/hash）；管理员与审计员可读，招聘官不可读。
- **Billing**：用量事件幂等；配额 soft/hard；周期发票（套餐 + AI 小时超额向上取整，6% 税，金额以分存储）；付款意图金额必须等于发票合计；仅管理员确认；退款上限为付款金额。
- **Transport**：Go 标准库 `net/http` REST API，`cmd/api` 可启动；Cookie 会话注入 Principal + Tenant；错误统一映射为 `{code,message}`；未实现的 usage 读取返回 501 而不是伪造空 200。

### 阶段 2 中发现并修复的缺陷

| # | 问题 | 修复 |
|---|---|---|
| 1 | `events.MemoryBus` 只支持精确事件名，审计无法订阅全部事件 | 增加 `"*"` 通配订阅（仅进程内开发用途，生产用 outbox + Kafka 消费者） |
| 2 | 测试辅助 `readyJob` 用招聘官调用 `ApproveJob` 导致 403 | 测试按真实规则用管理员批准；权限实现本身正确 |
| 3 | Recruiting memory store 同时实现多个端口，方法名冲突 | 改为每端口一个适配器（`Jobs()`/`Candidates()`/`Applications()`/`Offers()`），与 PostgreSQL 适配器拆分方式一致 |
| 4 | 用量窗口 `[since, until)` 用 `!Before(until)` 导致“现在”同一时刻的事件不被计入，硬配额未触发 | 明确半开区间，配额检查用 `now+1ns` 作为上界；新增测试回归 |
| 5 | 接受 Offer 可在 Application 仍为 interview 时直接 hire | 领域保持唯一合法路径；应用层检查必须为 offer 阶段，否则返回冲突 |
| 6 | `AuthSession` 未绑定租户，认证后需要外部传租户 | 登录时把租户写入会话；认证返回 Principal 后仍强制成员校验与租户匹配 |
| 7 | API Key 撤销需要按 ID 查找，原端口缺失 | 增加 `FindAPIKeyByID`；跨租户撤销返回 NOT_FOUND |
| 8 | usage HTTP 接口返回空 200，容易被误认为“没有用量” | 未实现返回 501 |
| 9 | 领域测试曾用 `float64` 表示奖金月数 | 统一为 `int` 月数（0..12） |

### 阶段 2 评分（高级技术专家视角）

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 边界清楚；Offer → Application 采用应用层反应，未跨聚合直接写 |
| 不变式与状态机 | 18/20 | 状态机与权限规则完整；补充了 hired 前置条件 |
| 租户与安全 | 18/20 | 会话绑定租户；API Key 哈希与租户校验；跨租户测试覆盖到各应用层 |
| 事件与一致性 | 16/20 | 事件 + 审计链已通；仍是内存总线，尚无持久化 outbox/Kafka |
| 错误与契约 | 17/20 | apperr 稳定；HTTP 映射已实现；未实现接口返回 501 |
| 可测试性 | 18/20 | 95 个 Go 测试；时钟注入；内存适配器契约；`go vet` 通过；race 需 C 编译器，本机无 gcc/cc 无法执行（已记录） |
| 工程/可维护性 | 16/20 | 分层清晰；部分 DTO 映射代码可进一步生成或精简 |
| **总分** | **87/100** | 可进入阶段 3：全局集成与生产适配器替换 |

### 阶段 2 已完成与未完成

已完成：9 个上下文的领域模型和评审；7 个上下文接入应用层（Identity、Recruiting、Interview、Evidence、Agent、Audit、Billing）；内存适配器；事件总线 + 审计消费者；HTTP REST 传输；命令行启动；跨租户/权限负向测试；Offer 接受触发 hiring 的跨聚合反应。

未完成（下一阶段）：PostgreSQL + RLS 真实适配器与迁移脚本；Kafka 事务 outbox；Temporal 工作流；AI/ASR Model Gateway 及真实供应商适配器；gRPC 内部传输；Redis 缓存；OIDC/SCIM 完整实现；通知模板/投递；多 Cell 部署与 Mesh；压力测试与容量基线；前端对接。

## 4.4 阶段 3 进展（本轮）

### 已完成

- **事务 Outbox**（`go/internal/platform/outbox`）：
  - `Publisher` 实现 `events.Bus`；`Publish` 只写 outbox 行（JSON payload），不直接调用下游；
  - `Drain` 按插入顺序投递到下游总线，成功后标记已发布；失败记录 `attempts/last_error` 并停止本批，保序重试；
  - `AutoDrain` 仅开发/测试用；生产用 `Run` 周期Dispatcher 或独立 worker；
  - 入站集成组合根已切换到 Outbox：应用服务 → Outbox → 下游总线 → 审计消费者。
  - 测试覆盖：持久化不投递、drain 投递、失败重试、非法 payload 不投递、保序停止、store 错误传播。
- **审计消费者幂等顺序修复**：先写审计成功再标记 `seen`；失败时由 outbox 重试，不会因先标记而丢审计。
- **审计窗口验证修复**：原 `VerifyChain` 要求窗口首条 `PrevHash == ""`，导致按 limit 截断后的查询永远报 broken chain；改为以窗口首条的 PrevHash 作为锚点，并新增 `VerifyFullChain` 供完整链校验；新增窗口测试。
- **PostgreSQL schema 与 RLS 迁移脚本**（`go/migrations/0001_init.sql`、`go/migrations/README.md`）：
  - 15 张租户表 + 全局 users/tenants；所有租户表 `tenant_id` 必填、`ENABLE+FORCE ROW LEVEL SECURITY`、`current_setting('app.tenant_id', true)` 策略（未设置即失败关闭）；
  - `audit_logs` 禁止应用角色 UPDATE/DELETE；outbox 表带未发布索引；
  - 迁移角色与 `ios_app` 应用角色分离说明、事务内 `SET LOCAL` 约定、7 条必须验证的负向用例。
- **平台适配器接口占位**（`go/internal/platform/postgres/driver.go`）：定义 `Pool/Tx/Querier/UnitOfWork` 接口与安全守卫清单；`Migrate` 在没有真实 pgx 适配器时明确返回错误，不静默成功。
- **HTTP 端到端测试**（`go/internal/transport/httpapi/e2e_test.go`）：
  - 真实 HTTP 流程：登录 → 建职位 → 提交 → 非管理员审批 403 → 管理员批准 → 发布 → 申请 → screening/interview/offer → Offer 创建/提交/审批/发送/接受 → 申请 hired → 面试会话 → 同意 → 评估草稿 → 单项复核提交 409 → 补全复核 → 提交成功 → 审计包含 7 个关键动作 → 招聘官读审计 403；
  - 跨租户 HTTP 测试：租户 B 不能提交/看到租户 A 的职位，租户 A 只见自己的职位；
  - 未认证 401、健康检查。
- **审计 API 返回 DTO**：不再直接暴露内部领域结构字段名；修复 e2e 中字段名为空的问题。
- **cmd/api 清理与优雅关闭**：去掉无意义的占位引用；支持 SIGINT/SIGTERM 关闭。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 审计消费者在写审计前就标记 `seen`，审计失败后重试会被跳过，导致丢审计 | 审计成功后才标记；失败返回错误让 outbox 重试 |
| 2 | 审计列表按 limit 截断窗口后 `VerifyChain` 报 broken chain，管理员查询失败 | 窗口首条作为锚点校验；完整链另用 `VerifyFullChain` |
| 3 | HTTP 审计接口直接返回领域结构和未导出字段，测试读不到 `tenant_id` | 增加 transport DTO 映射 |
| 4 | 旧 integration 直接使用内存总线，事件不可重试/不可持久化 | 应用服务改注入 Outbox Publisher，At-least-once 语义 + 幂等消费者 |

### 阶段 3 评分（高级技术专家视角）

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 边界稳定；没有跨上下文写仓储 |
| 不变式与状态机 | 18/20 | 与阶段 2 相同，HTTP 层验证了完整状态机 |
| 租户与安全 | 19/20 | 每层 context + outbox 租户 envelope + SQL RLS 设计 + 跨租户 HTTP 测试；真实 RLS 未在 PG 上跑 |
| 事件与一致性 | 18/20 | Outbox 落库/保序/重试/幂等消费者已实现；下游仍是进程内总线，未接 Kafka |
| 错误与契约 | 17/20 | HTTP DTO 与错误码稳定；审计 DTO 已修；分页/过滤等查询能力仍少 |
| 可测试性 | 19/20 | 端到端 HTTP 测试+Outbox 故障注入；共 100+ 测试；go vet 通过；race 仍受本机 gcc 限制 |
| 工程/可维护性 | 17/20 | Outbox 抽象清晰；迁移脚本完整；真实 pgx 适配器待实现 |
| **总分** | **88/100** | 阶段 3 入口条件满足；下一步是真实 PostgreSQL 适配器和生产化验证 |

### 阶段 3 补充：真实 PostgreSQL RLS 集成验证（本轮完成）

为了不只是“写了一份 SQL”，本轮在本机临时部署了 PostgreSQL 16.9（embedded 二进制，仅开发验证用，不进入仓库），并用真实驱动跑通了 RLS 负向测试：

- `go/migrations/0001_init.sql` 在 `ios_migrator` 角色下执行成功；
- `go/cmd/pgsetup` 创建 `ios_migrator` / `ios_app` / `interviewos` 数据库，验证角色定义（`ios_app` 非 superuser、无 CREATEDB/CREATEROLE、**NOBYPASSRLS**）；
- `go/internal/platform/pgtest`（`-tags pgtest`）使用 pgx/v5 连接，验证 8 条门禁：
  1. 未设置 `app.tenant_id` 时查询租户表返回 0 行（失败关闭）；
  2. 设置租户 A 后只看到租户 A 的 job；
  3. 租户 A 按 id 查租户 B 的 job → 0 行；
  4. 租户 A 插入 `tenant_id = tnt_b` 的行被 `WITH CHECK` 拒绝；
  5. 租户上下文为事务局部：回滚后下一事务看不到任何行（不泄漏）；
  6. `ios_app` 执行 `SET ROLE ios_migrator` 被拒绝；`ios_app` 拥有 0 张表；无 BYPASSRLS；
  7. `audit_logs` 的 `INSERT` 允许、`UPDATE` / `DELETE` 被拒绝（权限 + 只追加）；
  8. 租户内的 RLS 策略在 FORCE 模式下对 owner 也生效，seed 也必须带租户事务上下文。
- 迁移脚本中 `REVOKE UPDATE, DELETE ON audit_logs` 曾写在 `GRANT ... ON ALL TABLES` 之前，会被后置 GRANT 抵消；已把 REVOKE 移到全部 GRANT 之后并实测通过。
- 修复测试：`SET LOCAL ... = $1` 不支持绑定参数，改用 `SELECT set_config('app.tenant_id', $1, true)`；这是 PostgreSQL 的正确姿态（`SET` 语法不支持参数占位符）。

**注意**：当时这个验证是“RLS 策略与角色边界在真实 PG 上生效”的证据；本轮（阶段 3 第二轮）已进一步实现真实 pgx Repository 与组合根，详见 §4.5。

## 4.5 阶段 3 第二轮：真实 PostgreSQL 适配器落地

### 已完成

- **pgx Repository 适配器**（`internal/*/adapters/postgres`）：
  - Recruiting：Job / Candidate / Application / Offer
  - Interview：Session（含 consent JSONB、observers TEXT[]、manual_mode）
  - Evidence：Evaluation（含 items JSONB、提交/复核字段）
  - Agent：AgentRun（steps JSONB、审批/拒绝、token 计数）
  - Audit：只追加仓储（SELECT/INSERT，无 UPDATE/DELETE）
  - Identity：users、memberships、api_keys、auth_sessions
- **`platform/postgres`**：`DB.WithTenant`（事务内 `set_config('app.tenant_id', $1, true)`，嵌套复用同一事务，跨租户上下文返回 `ErrCrossTenant` 失败关闭）、`WithTx`（全局表/能力查询）、`Migrate`（schema_migrations + 每文件一事务）、pgx 错误判定（NoRows/唯一/外键）。
- **乐观锁**：`ddd.Aggregate.BaseVersion()` 记录加载版本；更新 SQL 带 `WHERE version = BaseVersion`，冲突返回领域 `ErrVersionConflict`。新增聚合初始版本为 1，插入时保存当前 Version（修复了“新建但尚未 Raise 的聚合 version 丢失”问题）。
- **组合根**：`integration.NewPostgresSystem(db, clock)` 用同一组 application service + PostgreSQL 仓储；与内存版只差适配器装配。
- **迁移版本化**：`0001` schema/RLS、`0002` 初版凭证查询函数、`0003` 作废、`0004` 用窄 SELECT 策略替换 SECURITY DEFINER、`0005` API Key 按 id 查询策略、`0006` audit `seq` 单调序列、`0007` 授予 `ios_app` audit 序列 USAGE。`cmd/migrate` 可用 `POSTGRES_MIGRATOR_DSN` + `MIGRATIONS_DIR` 执行。
- **真实 PG 集成测试**（`-tags pgtest`，本机 PostgreSQL 16.9）：
  - `TestRLSTenantIsolation`：RLS 8 条门禁；
  - `TestAdapterCRUDAndTenantIsolation`：Job/Candidate/Application/Offer/Interview/Evidence/Agent 跨适配器 CRUD、rehydrate、跨租户 not found；
  - `TestIdentityPostgresLoginAndTenantSwitch`：真实登录、会话解析、跨租户会话拒绝、API Key 创建/认证/撤销；
  - `TestAuditPostgresChain`：真实审计链、窗口校验、租户隔离、应用角色无法篡改；
  - `TestPostgresBackedHiringFlow` + `TestPostgresComposedFlow`：真实 PG 仓储上的端到端招聘/Offer/面试/证据/Agent 流程与审计事件。
- **默认构建无数据库依赖**：所有 PG 测试在 `pgtest` build tag 下；默认 `go test ./...` 21 包全通过。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 初始审计查询按 `occurred_at` 排序，同一毫秒事件顺序不确定，导致链校验误报 | 迁移 0006 增加 `audit_logs.seq BIGSERIAL`，按 `seq` 排序；迁移 0007 授予应用角色序列 USAGE |
| 2 | `SECURITY DEFINER` 凭证查询函数实际以 migrator 身份运行，FORCE RLS 下查不到行（登录/认证失败） | 放弃 bypass 方案：迁移 0004 改为窄 SELECT 策略（按事务内 hash 设置只看匹配行），RLS 始终生效，移除 BYPASSRLS 角色与函数 |
| 3 | 新建聚合若在首次保存前没有 Raise，`version` 不会持久化，后续更新冲突 | 插入语句保存 `Version`；新增 `BaseVersion()` 贯穿仓储更新条件；测试覆盖 |
| 4 | 迁移版次表记录后，修改旧迁移不会重新执行；ownership 修复不生效 | 新增编号迁移（0003 作废、0004 替换）而不是改历史；文档记录“只增不改迁移” |
| 5 | Job 的 `dept/location/jd/rubric_id` 可空，扫描到 `string` 报 “cannot scan NULL” | 适配器改为 `*string` + nil-safe 取值；实测通过 |
| 6 | 插入语句参数顺序与 `$` 占位符错位（version 与 created_at） | 统一按列顺序绑定并在 PG 集成测试中验证 status/version/时间字段 |
| 7 | 新会话 `observers` 为 nil，写入 TEXT[] NOT NULL 失败 | `Session.Observers()` 返回非 nil 空切片 |
| 8 | Identity API Key 撤销需要按 id 找租户，RLS 下查不到 | 迁移 0005 增加按 id 的窄 SELECT 策略；适配器先设事务上下文再查 |
| 9 | `cmd/api` 里残留占位引用、无优雅关闭 | 清理并加 SIGINT/SIGTERM shutdown |

### 阶段 3（第二轮）评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 不变；适配器不污染领域 |
| 不变式与状态机 | 18/20 | 不变；PG 与内存行为一致 |
| 租户与安全 | 19/20 | PG RLS + 角色 + 事务局部上下文 + 窄策略；无 BYPASSRLS；跨租户测试覆盖服务层与 SQL 层 |
| 事件与一致性 | 18/20 | Outbox + 真实 PG 仓储；审计链实测；下游仍是内存总线（Kafka 待办） |
| 错误与契约 | 17/20 | apperr 稳定；适配器错误映射；PG 错误码判定 |
| 可测试性 | 19/20 | 117 个 Go 测试（默认 21 包 + pgtest 22 包通过）；真实 PG 集成测试；`go vet`/gofmt 干净；race 仍受无 gcc 限制 |
| 工程/可维护性 | 18/20 | 每上下文独立适配器；组合根；迁移脚本版本化；存在 dev helper（pgsetup/migrate） |
| **总分** | **89/100** | 真实 PostgreSQL 适配器已落地并端到端验证 |

## 4.6 阶段 3 第三轮：持久化 Outbox、UoW、安全密码与计费持久化

### 本轮完成

- **Outbox 持久化**：`platform/outbox.NewPostgresStore(appDB, dispatchDB)`。业务写入沿用请求租户事务，事件与聚合行原子提交；dispatcher 通过独立角色 `ios_outbox_dispatcher` 读取跨租户待发行（迁移 0008–0010：两条 RLS 策略，SELECT 仅限待发行、UPDATE 允许写入发布状态）。标记已发布时先从 id 取租户，再在该租户事务中更新，写入同样受 `tenant_isolation` 约束。
- **请求级 UnitOfWork**：`httpapi.Server.WithUnitOfWork` + `postgres.DB.RunTenant`。认证中间件为每个请求开一个租户事务，响应先写入缓冲区，事务提交后才发送；处理器返回 4xx/5xx 时回滚；提交失败时丢弃缓冲的成功响应并返回 500，不谎报成功。仅在生产组合（PostgreSQL 仓储 + 持久化 Outbox）启用。
- **密码哈希**：新增 `identityapp.ScryptHasher`（scrypt，随机盐，每密码独立参数，常量时间比较，参数/长度上限防 DoS）；`cmd/api` 与 PostgreSQL 身份存储统一使用，`SimpleHasher` 仅作为测试替身。
- **审计链并发**：`audit/adapters/postgres.WithChain` 在租户事务内取 `pg_advisory_xact_lock`，串行化 `LastHash + Append`；配套并发测试（4 个 goroutine × 5 条）验证链不分叉。
- **计费持久化**：新增 `billing/application.BillingStore` 端口与 `billing/adapters/postgres`：subscriptions、invoices、payment_intents、quota_policies（迁移 0011），发票新增 `MarkPaid` 领域迁移；用量 `UsageStore` 持久化（幂等键 + 租户 RLS）；计费服务在持久化模式下覆盖订阅创建/取消、开票、支付确认（发票与 intent 原子更新）。
- **HTTP 用量端点**：`/api/usage` 不再是 501，返回当前租户的配额是否阻断（`quota_blocked`），租户来自认证上下文，仅 admin/auditor 可读。
- **生产组合根**：`cmd/api` 依据 `DATABASE_URL` / `DATABASE_DISPATCH_URL` 选择内存模式、混合模式或完整 PostgreSQL + 持久化 Outbox + UoW 模式；后台 dispatcher 定时排空 outbox。
- **文档**：重写 `migrations/README.md`（角色矩阵、窄策略、outbox RLS、迁移编号纪律、负向用例、已知未完成）。

### 本轮发现的缺陷与修复

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | dispatcher 的 outbox UPDATE 策略 `WITH CHECK (published_at IS NULL)` 导致无法标记已发布（新行违反策略） | 迁移 0010 改为 `WITH CHECK (true)`，SELECT 仍限待发行 |
| 2 | dispatcher 直接更新 outbox 时绕过租户事务，写入被 RLS 拒绝 | `MarkPublished/MarkFailed` 先解析租户再进入该租户事务，写入仍受 `tenant_isolation` |
| 3 | 认证中间件把 txCtx 传给 `s.runInTx` 时用了原始 `r.Context()`，事务里的处理器读不到 Principal，401 | 用已注入 Principal/Tenant 的 ctx 启动事务 |
| 4 | Job `requirements` 为空切片时写库为 NULL，违反 NOT NULL | 仓储写入前 `nonNilStrings` 归一化 |
| 5 | `audit_logs` 应用角色 DELETE 清理测试失败（只追加） | 测试用 migrator 角色清理，仍带租户事务 |
| 6 | 审计链并发下可能分叉（服务内 mutex 只保护单进程） | `WithChain` 事务内 advisory lock；并发测试覆盖 |
| 7 | 计费服务在持久化模式下 `ConfirmPayment` 不更新发票状态 | `Invoice.MarkPaid` 领域迁移；确认支付同时保存 intent 与发票 |
| 8 | `RehydrateInvoice/RehydratePaymentIntent` 等还原缺少 Aggregate 初始化，版本锁失效 | 补齐 `Aggregate: ddd.NewAggregate()` 与 `Restore(version)` |
| 9 | 测试残留行导致 List/计数误判 | 测试按租户清理；断言改为"包含目标且不含其他租户" |
| 10 | 混合模式下启用请求事务会让已投递的内存 outbox 事件无法撤回 | 仅在持久化 Outbox 模式下启用 UoW；`cmd/api` 打印明确警告 |

### 本轮验证

- 默认构建：21 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 测试函数 **127** 个。
- `-tags pgtest`：**24** 个包含测试的包全部通过（本机 PostgreSQL 16.9）。新增：Outbox 持久化（待发、投递、失败重试、不重复投递、跨租户）、Identity PG 登录/会话/API Key、Audit PG 链与并发、计费 PG（用量幂等/配额/发票/支付/订阅）、HTTP + UoW 原子性与提交后响应、持久化 Outbox 组合流程。
- Node 旧系统回归：38/38 通过。
- 仍未执行：`go test -race`（环境无 gcc）。

### 本轮评分（高级架构师/测试专家视角）

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 新增领域方法保持纯领域；适配器不污染 |
| 不变式与状态机 | 18/20 | 发票支付状态机补齐；审计链并发不再分叉 |
| 租户与安全 | 19/20 | 请求级事务、窄策略、dispatcher 最小权限、scrypt 哈希 |
| 事件与一致性 | 19/20 | 持久化 outbox + UoW 原子提交；提交失败不谎报；仍有 Kafka 下游待办 |
| 错误与契约 | 17/20 | 稳定 apperr；提交失败映射 500；dispatcher 错误日志 |
| 可测试性 | 19/20 | 127 个测试；真实 PG 并发/事务/端点覆盖；race 环境受限 |
| 工程/可维护性 | 18/20 | 组合根按环境选择；迁移只增不改；文档与角色表更新 |
| **总分** | **91/100** | |

### 仍未完成（截至本轮）

- Kafka 下游 Broker、消费者组、重试/死信主题；Outbox 清理归档与指标（PostgreSQL Outbox 本身已落地）
- Temporal 工作流；AI/ASR Model Gateway 与真实供应商；通知投递；OIDC/SCIM 完整实现；gRPC
- 压测/容量基线；前端对接；多 Cell/Mesh 部署演练
- 平台操作（建租户/停租户/配额变更）还没有写入审计链
- 迁移执行器的生产形态：无 down migration、无 dry-run；连接池参数尚未全部经环境变量暴露

## 4.7 阶段 3 第四轮：平台管理控制台（租户管理 + 租户用量）

用户明确要求"管理员必须管理租户与租户用量"，此前 Go 后端只有 Tenant 领域模型，没有应用服务、持久化、平台身份与 HTTP 入口。本轮补齐完整的平台控制面。

### 本轮完成

- **平台身份**：`User.platformAdmin` 字段与 `GrantPlatformAdmin`；`BootstrapPlatformAdmin` / `LoginPlatform` / `AuthenticatePlatform`；独立的 `PlatformSession`（非租户绑定）与 `platform_sessions` 表；平台会话 cookie `ios_platform_session` 与租户会话 `ios_session` 完全分离。迁移 0012。
- **平台管理服务**：`tenant/application`（`Create`/`List`/`Get`/`Suspend`/`Reactivate`/`Close`/`AssignCell`），全部受 `auth.PlatformGuard` 保护；租户 ID 服务端生成；slug 唯一；乐观锁版本（迁移 0013）。
- **租户持久化**：`tenant/adapters/postgres`。控制面读取在 `WithPlatform` 事务里（`tenant_platform_admin` SELECT 策略）；租户创建/状态变更仍进入该租户自己的事务（`tenant_self`），不存在跨租户写路径。内存仓储同契约。
- **平台用量**：`billing.Service.PlatformTenantUsage` 返回指定租户的 AI 小时/ASR 分钟/token/座位与配额；`PlatformSetTenantQuota` 配置配额。查询与写入仍走租户事务与 RLS。
- **HTTP 控制台**：`/api/platform/auth/login|logout|session`、`/api/platform/tenants`（GET/POST）、`/api/platform/tenants/{id}/suspend|reactivate|close|cell|usage|quota`。平台会话 cookie 只发给 `/api/platform`；租户 API 不接受平台会话，平台 API 不接受租户会话。
- **安全收紧**：平台管理员账号不能通过租户 `Login` 路径获得租户会话；`auth.Guard` 继续拒绝任何 `PlatformAdmin` 主体进入租户用例。
- **迁移并发锁**：`Migrate` 增加 `pg_advisory_lock`，避免 CI/多 Pod 并发迁移时 DDL 竞争（本轮在全量并行测试中实际观察到一次间歇失败后修复）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 并发执行迁移时 `schema_migrations` 竞态，偶发 DDL 冲突 | `Migrate` 内取会话级 advisory lock，连接关闭自动释放 |
| 2 | 平台管理员账户可通过租户登录接口拿到租户会话 | 租户 `Login` 显式拒绝 `IsPlatformAdmin` 用户 |
| 3 | 租户 slug 重复依赖错误字符串判断 | 领域新增 `ErrSlugExists`，PG 适配器用 `IsUniqueViolation` 映射 |
| 4 | 平台用量响应里配额字段没有 JSON 标签（输出 `IncludedHours`/`Mode` 而不是 snake_case） | `QuotaPolicy` 补 `json` 标签，与 API 契约一致 |
| 5 | 平台测试复用旧租户状态导致偶发 skip/fail | 测试使用每轮唯一 slug 并清理生命周期 |
| 6 | 平台用量查询若不走平台鉴权会泄露任意租户数据 | 服务层 `PlatformGuard` + HTTP 层平台 cookie，双层校验 |

### 本轮验证

- 默认构建：**22** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **104** 个、测试函数 **141** 个。
- `-tags pgtest`：**25** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增：平台控制面端到端（平台登录→建租户→列表→挂起→分配 cell→配额→用量→租户事务防越权）、平台控制面 HTTP + PG、身份平台会话与租户用例互斥、租户应用服务（平台专属权限、生命周期、重复 slug）、计费平台用量/配额。
- Node 旧系统回归：38/38 通过。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | Tenant 应用服务、平台身份与租户身份分离清晰 |
| 不变式与状态机 | 18/20 | 租户生命周期 CF、乐观锁；平台会话与租户会话严格隔离 |
| 租户与安全 | 19/20 | 平台读取策略窄、写入仍按租户 RLS；平台账户无法进租户用例 |
| 事件与一致性 | 18/20 | 平台操作审计事件尚未全部接入（租户生命周期事件仅在领域层） |
| 错误与契约 | 18/20 | slug 冲突/不存在/非法状态映射稳定；用量 DTO 修正 |
| 可测试性 | 19/20 | 141 个测试覆盖内存与真实 PG；迁移并发锁已验证 |
| 工程/可维护性 | 18/20 | 控制面独立 transport 文件；角色/迁移文档待补充 |
| **总分** | **92/100** |  |

## 4.8 阶段 3 第五轮：会话服务端吊销与 API Key 权限模型

### 本轮完成

- **服务端登出（租户 + 平台）**：`Logout` / `RevokeSession` / `RevokePlatformSession` 用例；`POST /api/auth/logout` 与 `/api/platform/auth/logout` 现在写入 `revoked_at`，被复制的 token 立即失效。迁移 0014 为两张会话表加窄 UPDATE 策略（按事务内 token hash 定位唯一一行）。内存与 PG 适配器同步实现。
- **API Key 权限模型**：`auth.Principal.Machine` 显式标记机器主体；scope 目录（`auth.MachineScopes`：读/写 jobs、interviews，写 applications、evaluations、offers、agent）；`CreateAPIKey` 拒绝目录外的 scope；传输层按"方法 + 路径"强制校验（`scope.go`），未映射端点 fail closed；审批类动作（职位/Offer/Agent 审批）标记为 human-only，机器 key 永远不能审批。
- **API Key 管理接口**：`GET/POST /api/api-keys`、`POST /api/api-keys/{id}/revoke`，admin-only；列出时不返回原始 key 或 hash；创建响应只返回一次原始 key；TTL 与 scope 校验。
- **Bearer 认证**：租户 API 新增 `Authorization: Bearer ios_key_...` 路径（优先 cookie，其次 Bearer），机器主体仍受租户 RLS 约束。
- **测试**：scope 强制（读 key 不能写、不能审批/审计/用量，写 key 不能审批，未知 scope 被拒）、Bearer 伪造 401、吊销后 401、租户/平台登出的服务端吊销（内存 + 真实 PG）、API Key 管理 HTTP（含列表不泄露 raw key、admin-only）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 登出仅清 cookie，会话行仍有效（复制的 token 可用到过期） | 服务端写入 `revoked_at`；迁移 0014 窄 UPDATE 策略 |
| 2 | API Key 认证把机器主体当普通 recruiter，scope 从未被执行 | `Machine` 标记 + 传输层 scope 映射强制校验 |
| 3 | API Key 可申请任意 scope 字符串（如 `jobs:approve`），实际无约束 | scope 目录校验，创建时拒绝未知 scope；审批类 human-only |
| 4 | scope 路由匹配用 `len(segs) >= 2`，`/api/jobs` 集合端点没匹配上（403） | 改为集合/动作分别判断，`>= 1` + 长度分支 |
| 5 | `create` 测试中用 `auth` 包但缺少导入、临时变量未用 | 修正导入与断言 |
| 6 | API Key 无法在 HTTP 层管理（只有领域/应用能力） | 新增管理端点，列表不含敏感字段 |

### 本轮验证

- 默认构建：**22** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **109** 个、测试函数 **149** 个。
- `-tags pgtest`：**25** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增：会话吊销 PG 测试（租户 + 平台 + 机器主体标记）。
- Node 旧系统回归：38/38 通过。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 会话/密钥仍属 Identity；传输层只做授权编排 |
| 不变式与状态机 | 18/20 | 登出/吊销状态机完整；revoked 会话不可再用 |
| 租户与安全 | 20/20 | 机器最小权限、human-only 审批、服务端吊销、RLS 窄策略 |
| 事件与一致性 | 17/20 | 机器调用尚未在审计链留下 actor=api_key 的记录（待办） |
| 错误与契约 | 18/20 | scope 不足 403、无效 key 401、未知 scope 400 |
| 可测试性 | 19/20 | 149 个测试；HTTP + 真实 PG 覆盖吊销与 scope |
| 工程/可维护性 | 18/20 | scope 映射集中、fail closed；文档已同步 |
| **总分** | **92/100** | 安全维度补齐，事件/审计仍是下一轮的短板 |

## 4.9 阶段 3 第六轮：审计归属（actor 贯穿异步链路）

### 本轮完成

- **事件元数据贯穿**：`events.Envelope.Metadata` 新增归属约定（`actor_type` / `actor_id`）；`auth.Principal.AuditActor()` 与 `auth.EventMetadata(ctx)` 从已认证主体生成归属；`domain.Event.Metadata` 与上下文归属合并。
- **四类应用服务写入归属**：Recruiting、Interview、Evidence、Agent 发布事件时附带操作者归属，机器主体标为 `api_key`、人类为 `user`。
- **Outbox 持久化归属**：`outbox.Entry.Metadata`、内存与 PostgreSQL store 均保存并回放 `metadata`；迁移 `0015_outbox_metadata.sql` 为 `outbox` 加 `metadata JSONB NOT NULL DEFAULT '{}'`。
- **审计消费端读取归属**：`auditConsumer` 从事件元数据解析 actor；未知/缺失时回退为 `system`，保持内部任务兼容。
- **测试**：人类操作审计归属为 `user/recruiter-1`、机器操作归属为 `api_key/key_abc123`；元数据经内存 outbox 与真实 PostgreSQL outbox 均不丢失；无归属事件回退为 `system`。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 审计链把所有事件都记成 `system`，无法区分人与机器操作 | 归属元数据从主体一路传到审计 |
| 2 | Outbox 只持久化 payload，丢弃 metadata，异步消费时主体丢失 | `Entry.Metadata` + `metadata` 列迁移 0015 |
| 3 | 机器主体审计 id 与用户 id 可能混淆 | 机器主体用 key id，类型为 `api_key` |

### 本轮验证

- 默认构建：**22** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **111** 个、测试函数 **154** 个。
- `-tags pgtest`：**25** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增：真实 PG outbox 归属贯穿测试。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 归属通过事件元数据传递，上下文之间无直接依赖 |
| 不变式与状态机 | 18/20 | 无变化 |
| 租户与安全 | 20/20 | 机器审批、scope、吊销维持；审计可追溯机器主体 |
| 事件与一致性 | 19/20 | 归属贯穿 outbox；审计链可区分 user/api_key/system |
| 错误与契约 | 18/20 | 元数据缺失时回退明确 |
| 可测试性 | 19/20 | 154 个测试；内存与真实 PG 两条链路均覆盖 |
| 工程/可维护性 | 18/20 | 归属约定集中、迁移只增不改 |
| **总分** | **93/100** | 事件/审计短板已补齐 |

## 4.10 阶段 3 第七轮：租户生命周期强制（停用/关闭即拒绝访问）

上一轮已实现平台管理员挂起/关闭租户，但认证层没有检查租户状态：已签发的会话、API Key 仍然可用，登录也能继续。

### 本轮完成

- **Identity 租户目录端口**：`TenantDirectory{ TenantStatus(ctx, tenantID) }`，`Service.WithTenantDirectory` 启用；Identity 只读取状态，不读取租户数据。
- **三条认证路径强制检查**：`Login`、`AuthenticateAsTenant`（每个请求）、`AuthenticateAPIKey`（每次调用）遇到 `suspended`/`closed` 返回 403 `TENANT_UNAVAILABLE`；`Reactivate` 后立即恢复。
- **持久化**：`tenant/adapters/postgres.TenantStatus` 在该租户自己的事务里读取（`tenant_self`，无跨租户读路径）；内存仓储同契约。
- **组合根**：`cmd/api` 两种模式都接入目录；`integration` 组合通过同一 PostgreSQL 仓储。
- **测试**：内存（登录→停用→会话/密钥拒绝→恢复）；真实 PostgreSQL（平台建租户→租户登录与建 Key→挂起后全部拒绝→恢复）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 租户被停用/关闭后，既有会话与 API Key 仍有效，登录仍可继续 | 认证三条路径接入租户状态检查 |
| 2 | 认证层缺少读取租户状态的窄端口 | 新增 `TenantDirectory` 与 `TenantStatus` |
| 3 | 生产组合根未接目录 | 内存与 PostgreSQL 两种模式都接入 |

### 本轮验证

- 默认构建：**22** 个包全部通过；`go vet` 通过；`gofmt` 干净。
- `-tags pgtest`：**25** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 认证只通过窄端口读状态，不耦合租户控制面 |
| 不变式与状态机 | 18/20 | 租户状态成为访问闸门；恢复后会话恢复 |
| 租户与安全 | 20/20 | 停用/关闭立即生效；无跨租户读路径 |
| 事件与一致性 | 18/20 | 停用动作本身尚未审计（下一轮补齐） |
| 错误与契约 | 18/20 | 403 `TENANT_UNAVAILABLE` 明确可辨 |
| 可测试性 | 19/20 | 内存 + 真实 PG 双链路 |
| 工程/可维护性 | 18/20 | 目录端口易替换；文档已同步 |
| **总分** | **93/100** | 生命周期真正生效 |

## 4.11 阶段 3 第八轮：平台操作审计（控制面写入租户审计链）

### 本轮完成

- **租户控制面审计**：`tenantapp.Auditor` 端口；`Create`/`Suspend`/`Reactivate`/`AssignCell`/`Close` 成功变更后写入该租户审计链（`platform.tenant_created` 等），失败的状态迁移不写。平台管理员由 `auth.PlatformGuard` 解析为 actor，元数据带 `actor_scope=platform`。
- **配额变更审计**：`billingapp.QuotaAuditor` 端口；`PlatformSetTenantQuota` 成功后写 `platform.tenant_quota_set`（含 `included_hours`/`mode`）；非法配额在写入前被拒绝、不产生记录。
- **组合根接线**：`integration.newTenantAuditor` 同时实现租户与计费两个审计端口；内存、PostgreSQL 仓储、持久化 outbox 三种组合均接入。
- **测试**：租户生命周期 5 个动作逐一审计、被拒迁移不审计；配额变更审计与非法参数不审计；内存组合下平台 actor 归属与 `actor_scope`；真实 PostgreSQL 下平台操作写入被审计租户链、auditor 可读且租户不能互读。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 平台建租户/停租户/改配额无审计记录（上一轮遗留） | 两个审计端口 + 组合根接线；失败迁移不写 |
| 2 | 配额在生产组合中改变后无法追溯操作者 | `PlatformSetTenantQuota` 成功路径写审计 |
| 3 | 管理端审计读取按租户隔离，平台操作需出现在被管租户链中且不跨租户泄露 | 写入被管租户的链；跨租户读取测试验证 |

### 本轮验证

- 默认构建：**22** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **117** 个、测试函数 **162** 个。
- `-tags pgtest`：**25** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增：平台操作审计（内存与 PG）、配额变更审计、租户生命周期审计。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 控制面审计经端口注入，Tenant/Billing 不依赖 Audit 具体实现 |
| 不变式与状态机 | 18/20 | 失败迁移不产生审计记录；配额校验先于审计 |
| 租户与安全 | 20/20 | 审计写入被管租户的 RLS 链，租户间不可互读 |
| 事件与一致性 | 19/20 | 平台操作审计完整；注意审计写入是同步尽力而为（未与状态变更同事务） |
| 错误与契约 | 18/20 | 审计写失败记录日志但不回滚；后续可纳入 UoW |
| 可测试性 | 19/20 | 162 个测试；内存与真实 PG 双链路 |
| 工程/可维护性 | 18/20 | 复用单一 auditor 适配器；迁移只增不改 |
| **总分** | **94/100** | 平台操作可审计 |

## 4.12 阶段 3 第九轮：多 Worker Outbox 认领与死信

### 本轮完成

- **租约认领**：`outbox.Entry` 增加 `DeadLettered`；`Store` 可选扩展 `Claimer{Claim(ctx, workerID, lease, limit)}` 与 `DeadLetterer`。`PostgresStore.Claim` 用 `SELECT ... FOR UPDATE SKIP LOCKED` 认领待发行并写入 `locked_until`/`locked_by`，多副本 dispatcher 不会重复投递；租约到期可被重新认领。
- **死信**：超过重试上限（`Publisher.WithWorker(..., maxAttempts)`，默认 10）的行进入死信（`dead_lettered_at`），保留供人工检查，不再被 `Pending`/`Claim` 返回；内存 store 同契约。
- **Publisher**：`WithWorker(workerID, lease, maxAttempts)`；对支持 Claim 的 store 始终走租约认领（即使未显式调用 WithWorker），单 worker 的 `Pending` 路径保留给内存 store。
- **组合根**：`integration.NewPostgresSystemDurable` 与 `cmd/api` 默认以 30 秒租约、10 次上限运行 dispatcher。
- **迁移 0016**：`locked_until`、`locked_by`、`dead_lettered_at` 列与认领索引；dispatcher 的 RLS 策略不变。
- **测试**：4 个并发 worker 对 20 条事件认领投递，每条恰好一次；超过上限的行进入死信且不再投递；内存 store 的 claim/死信路径。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 多副本 dispatcher 用 `Pending` 读取时可能重复投递同一行（注释中标注为待办） | `SKIP LOCKED` + 租约认领 |
| 2 | 失败事件无限重试，没有死信出口 | 重试上限 + 死信表字段与查询 |
| 3 | 认领后若 worker 崩溃，行会永久锁定 | 租约到期自动可认领 |
| 4 | 多个 PG 包并行测试共用同一数据库互相干扰 | PG 集成套件用 `-p 1` 串行执行（文档与下一轮可考虑每包独立 schema） |

### 本轮验证

- 默认构建：**22** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **119** 个、测试函数 **166** 个。
- `-tags pgtest -p 1`：**25** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增：并发认领恰好一次、死信上限、认领/死信内存路径。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 18/20 | 认领/死信是平台基础设施端口扩展，未污染领域 |
| 不变式与状态机 | 19/20 | 认领→投递→发布/失败/死信状态机完整；租约可恢复 |
| 租户与安全 | 20/20 | 认领仍由 dispatcher 角色在 RLS 下执行，无跨租户写路径 |
| 事件与一致性 | 20/20 | 多 worker 恰好一次；重试有界；死信可观测 |
| 错误与契约 | 18/20 | 死信保留 last_error；失败不再无限循环 |
| 可测试性 | 19/20 | 166 个测试；并发认领与死信用真实 PG 验证 |
| 工程/可维护性 | 18/20 | 契约集中在 outbox 包；迁移只增不改 |
| **总分** | **95/100** | 事件基础设施补齐多副本与死信 |

## 4.13 阶段 3 第十轮：AI 配额闸门与模型用量计量（跨上下文）

### 本轮完成

- **Agent 配额端口**：`agentapp.QuotaGuard{CheckAIQuota}`；`StartRun` 在创建运行前检查当前租户的 AI 配额，硬配额耗尽时拒绝并返回 `402 AI_QUOTA_EXCEEDED`。组合根 `integration.newAgentQuota` 把 Billing 适配为端口，Agent 不导入 Billing。
- **配额错误携带公开明细**：`apperr.Error.Detail` + `WithDetail`；`writeError` 输出 `detail`（`used_hours`/`included_hours`）。配额超限在 HTTP 层返回 402 与稳定 code。
- **模型用量计量端口**：`agentapp.UsageRecorder{RecordLLMTokens}`；`CompleteRun` 成功后按 `prompt+completion` 记录 `llm_tokens`，幂等键 `agent:<runID>:complete` 防止重试重复计费；组合根 `integration.newAgentUsage` 适配 Billing。
- **组合根接线**：内存、PostgreSQL、持久化 outbox 三种组合均接入配额与计量。
- **修复计费缺陷**：`RecordUsage` 未给事件分配 id，真实 PostgreSQL 下第二条不同事件会撞 `usage_events` 主键（内存仓储自己补了 id，掩盖了问题）；现由服务层统一分配。
- **测试**：硬配额耗尽拒绝 Agent 运行并返回 402+detail、软配额放行；完成运行后 `llm_tokens` 计入用量；HTTP 层 402 映射与失败不创建运行；真实 PostgreSQL 下服务层连续记录两条用量事件成功且幂等键去重。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Agent 运行从不检查 AI 配额，硬配额形同虚设 | `StartRun` 预检 `QuotaGuard`，超限拒绝 |
| 2 | 模型完成后的 token 用量从不入库，平台用量看不到 LLM 消耗 | `CompleteRun` 记录 `llm_tokens`，幂等键防重复 |
| 3 | `RecordUsage` 不分配事件 id，PostgreSQL 第二条用量事件主键冲突 | 服务层生成 `use_` id；PG 回归测试覆盖 |
| 4 | 配额错误无法携带已用/额度信息 | `apperr.Detail`，HTTP 402 输出 detail |

### 本轮验证

- 默认构建：**22** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **122** 个、测试函数 **170** 个。
- `-tags pgtest -p 1`：**25** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增：服务层连续用量记录（PG）、Agent 配额与计量（内存组合）、HTTP 402。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | Agent 与 Billing 通过窄端口交互，无直接导入 |
| 不变式与状态机 | 19/20 | 配额拒绝发生在运行创建前；完成才计量 |
| 租户与安全 | 20/20 | 配额按租户计算；用量写入走租户 RLS 与幂等键 |
| 事件与一致性 | 19/20 | 计量在发布之后以幂等键写入；计量失败不吞掉已存运行（尽力而为，后续可纳入 UoW） |
| 错误与契约 | 19/20 | 402 + `AI_QUOTA_EXCEEDED` + detail |
| 可测试性 | 19/20 | 170 个测试；真实 PG 暴露并验证了 id 缺陷 |
| 工程/可维护性 | 19/20 | 适配器集中在组合根；配额与用量端口可替换 |
| **总分** | **95/100** | AI 成本控制闭环落地 |

## 4.14 阶段 3 第十一轮：模型网关端口与 OpenAI-compatible 适配器

### 本轮完成

- **平台模型网关端口**：`platform/modelgateway`——`Gateway.Complete(Request) (Response, error)`、消息/用量/错误哨兵、`ExtractJSON`（剥离 markdown 围栏、校验完整 JSON 对象，不猜测修复）。
- **OpenAI-compatible 适配器**：`openaicompat.New(Config)` 校验必填配置（缺 `LLM_BASE_URL`/`LLM_API_KEY`/`LLM_MODEL` 即报错，不静默回退）；调用 `POST {base}/chat/completions`、Bearer 鉴权、`response_format=json_object` 在不支持的网关（400/422/501）只重试一次且不重复计费；401/5xx 不重试；超时映射 `ErrTimeout`；响应 8MiB 上限；错误信息不含 API key。
- **Agent 执行端口**：`agentapp.ModelInvoker` + `ExecuteRun`；未配置网关时返回 503 `MODEL_NOT_CONFIGURED`（不伪造响应）；配额预检；成功后写入模型/供应商/output/token 并计量，run 保持 `completed` 等待人工审批；供应商失败将 run 标为 failed 并映射 502/504；已完成/非 running 的运行返回 409。
- **组合根与路由**：`integration.WithModelGateway` 适配网关到 Agent 端口；`cmd/api` 仅在 `LLM_PROVIDER=openai` 且配置完整时启用（缺配置保持禁用并显式 503；配置存在但非法 fail fast）；`POST /api/agent-runs/{id}/execute`，机器 API key 需要 `agent:write` 且同样不能审批。
- **测试**：适配器协议测试（鉴权/路径/模型路由/JSON 模式回退/不重试 401/空响应与非法响应/错误不泄露 key）；`ExtractJSON`；`ExecuteRun` 不自动审批、未配置 503、失败标 failed、超时 504、配额预检、权限；HTTP 503/200 与自审批拒绝；组合系统经假供应商端到端并验证 token 计量。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Agent 只有外部手动 `complete`，Go 侧没有真实模型调用路径（Model Gateway 缺失） | 平台端口 + OpenAI-compatible 适配器 + `ExecuteRun` |
| 2 | 未配置供应商时没有任何可供调用方区分的显式错误 | 503 `MODEL_NOT_CONFIGURED`，不伪造输出 |
| 3 | 模型输出可能带 markdown 围栏或前后说明，直接入库不可靠 | `ExtractJSON` 严格提取并校验，失败即拒绝 |
| 4 | 不支持的 `response_format` 会导致所有请求失败；盲目重试会重复计费 | 仅对 400/422/501 重试一次，其他错误不重试 |
| 5 | 适配器错误可能包含敏感配置或上游原文 | 错误只保留状态码/通用短语，测试断言不含 key |

### 本轮验证

- 默认构建：**24** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **130** 个、测试函数 **188** 个。
- `-tags pgtest -p 1`：**27** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。本轮新增测试为纯内存/假供应商，无新迁移。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 网关是平台端口；Agent 不含供应商 SDK/HTTP |
| 不变式与状态机 | 19/20 | 执行不自动审批；失败/超时进入 failed；非 running 拒绝 |
| 租户与安全 | 19/20 | 配额预检；错误不泄露密钥；execute 受角色与机器 scope 限制 |
| 事件与一致性 | 19/20 | 输出与事件按现有 outbox 顺序写；模型调用本身不在事务内（长调用不占事务，符合设计） |
| 错误与契约 | 19/20 | 503/502/504 与稳定 code；JSON 严格校验 |
| 可测试性 | 19/20 | 188 个测试；假供应商验证协议、重试与计量 |
| 工程/可维护性 | 19/20 | 适配器可替换；角色模型路由与 Node 配置一致 |
| **总分** | **95/100** | 真实模型调用路径打通，仍需真实供应商验证 |

## 4.15 阶段 3 第十二轮：AI 同意闸门与撤回级联（Interview ↔ Evidence）

### 本轮完成

- **AI 评估同意闸门**：`evidenceapp.ConsentReader{ MustAllowAI(ctx, sessionID) }` 窄端口；`CreateDraft` 与 `AttachAIDraft` 均校验 `ai_evaluate` 目的，未同意/仅录屏/已撤回一律 403 fail closed；`AttachAIDraft` 在附加时重新校验（草稿创建后撤回同意也不会写入 AI 证据）。
- **Interview 只读端口**：`interviewapp.Service.ConsentFor(ctx, sessionID)` 返回当前同意状态与 purpose，供其他上下文做目的门禁；不暴露候选人内容。
- **撤回同意级联删除**：Evidence 仓储新增 `DeleteBySession`（内存 + PostgreSQL）；`evidenceapp.PurgeForSession` 删除该会话所有评分卡。集成层订阅 `interview.consent_withdrawn` 触发清理，审计链保留撤回记录。
- **组合根接线**：内存、PostgreSQL、持久化 outbox 三种组合都把 Interview 的同意视图适配为 Evidence 的端口，并在持久化模式下由 outbox 投递触发清理。
- **测试**：无同意/仅录音/显式同意三态；撤回后评分卡消失（`NOT_FOUND`）、审计保留、不能再建 AI 草稿；跨租户不能撤回或清理他人会话；手动人工评审不受 AI 同意闸门影响；Evidence 端口单元测试（创建与附加都校验、人工评审不查询 AI 同意、Purge 幂等）；真实 PostgreSQL 下验证持久化评分卡被删除且撤回审计存在。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Evidence 创建 AI 草稿时完全不检查候选人 `ai_evaluate` 同意（领域有 purpose 模型但应用层从未校验） | `CreateDraft`/`AttachAIDraft` 经窄端口强制校验 |
| 2 | 候选人撤回同意后，已生成的 AI 评分卡仍保留（PRD/Node 要求删除音频、转录与评分卡；Go 侧只有事件没有反应） | 订阅 `consent_withdrawn` 调用 `PurgeForSession` 删除评分卡 |
| 3 | 同意状态跨上下文没有只读入口 | `ConsentFor` + 集成层适配器 |
| 4 | `DeleteBySession` 缺失，无法按会话清理派生数据 | 仓储端口 + 内存/PG 实现 |

### 本轮验证

- 默认构建：**24** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **134** 个、测试函数 **196** 个。
- `-tags pgtest -p 1`：**27** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增：持久化评分卡撤回清理、同意闸门（PG）、跨租户安全。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | Interview 与 Evidence 通过窄端口交互，互不导入 |
| 不变式与状态机 | 19/20 | 同意 purpose 成为 AI 门禁；撤回驱动派生数据删除 |
| 租户与安全 | 20/20 | 撤回级联按租户清理；跨租户不可撤回/清理；审计只追加 |
| 事件与一致性 | 19/20 | 持久化模式由 outbox 投递触发清理（至少一次）；内存模式同步 |
| 错误与契约 | 19/20 | 未同意 403；清理失败会让事件重试（不静默丢失） |
| 可测试性 | 19/20 | 196 个测试；内存与真实 PG 双链路 |
| 工程/可维护性 | 18/20 | 适配器集中在组合根；后续可把清理纳入同一事务（当前为事件后处理） |
| **总分** | **95/100** | 同意闸门与撤回清理落地 |

## 4.16 阶段 3 第十三轮：运行可观测与运维入口（就绪探针、请求 ID、panic 恢复、死信管理、优雅停机）

### 本轮完成

- **就绪/存活分离**：`/api/health` 仍为存活探针；新增 `/api/ready` 检查数据库（`appDB.Ping`）并输出运行模式（`in-memory`/`postgres`/`postgres-durable`），依赖失败返回 503 + `NOT_READY`；运行时信息不含任何密钥。
- **请求关联**：全局限流中间件为每个响应写 `X-Request-Id`；安全的客户端 ID 透传，不安全值（空格/换行/超长）替换为服务端生成值，防止日志注入。
- **panic 恢复**：任一 handler panic 被恢复为 500，堆栈只写服务端日志，不返回客户端；进程继续服务。
- **访问日志**：方法、路径（不含 query）、状态、耗时、请求 ID；不记录 header/cookie/body。
- **死信运维 API**（平台管理员）：`GET /api/platform/dead-letters` 列出死信（不含 payload），`POST /api/platform/dead-letters/{id}/requeue` 重新投递；支持 outbox 的 `Requeuer` 端口（内存 + PostgreSQL）。
- **优雅停机**：`cmd/api` 停止接收请求后先取消 worker 上下文并等待 dispatcher 退出（10s 上限），再关闭数据库连接池，避免后台 worker 在连接池关闭后继续使用连接。
- **测试**：存活/就绪分离与依赖失败 503；请求 ID 生成/透传/注入防护；panic 恢复 500 且不泄露堆栈；敏感 header 分类；死信列表/重投/权限（未认证、租户会话、未知动作）；PG 死信重投；内存死信重投与非死信重投失败；真实进程冒烟（内存与 PostgreSQL 两种模式 `/api/ready` 200，未认证 `/api/jobs` 401）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 只有 `/api/health` 静态 OK，编排器无法判断数据库是否可用 | `/api/ready` + `WithReadiness` 依赖检查 |
| 2 | handler panic 会终止整个进程，客户端拿不到可诊断响应 | 恢复中间件返回 500 + 请求 ID，堆栈只进日志 |
| 3 | 无法把客户端报错与日志关联 | `X-Request-Id` 生成/透传与访问日志 |
| 4 | 死信只能躺在数据库里，运维无法查看或重投 | 死信列表/重投 API + `Requeuer` 端口 |
| 5 | 停机时 dispatcher 可能在连接池关闭后继续运行 | 取消 worker 上下文并等待退出后再关池 |
| 6 | 重复 `WriteHeader` 可能重复写入状态（状态记录器与缓冲响应） | `statusRecorder` 只写一次，符合 net/http 契约 |

### 本轮验证

- 默认构建：**24** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **139** 个、测试函数 **204** 个。
- `-tags pgtest -p 1`：**27** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。
- 进程冒烟：内存模式与 PostgreSQL（持久化 outbox）模式下 `/api/ready` 均 200 并报告模式；未认证 `/api/jobs` 401；响应带 `X-Request-Id`。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 运维能力在 platform/transport；领域不受影响 |
| 不变式与状态机 | 19/20 | 死信重投恢复可投递状态；无变化 |
| 租户与安全 | 20/20 | 死信 API 平台专属；不暴露 payload；日志无密钥/无注入 |
| 事件与一致性 | 19/20 | 重投保留 payload/metadata；租约字段清空 |
| 错误与契约 | 19/20 | 503 `NOT_READY`/`OUTBOX_NOT_SUPPORTED`；500 不泄露堆栈 |
| 可测试性 | 20/20 | 204 个测试；进程级冒烟覆盖两种运行模式 |
| 工程/可维护性 | 19/20 | 中间件集中；停机顺序显式 |
| **总分** | **96/100** | 可观测与运维闭环 |

## 4.17 阶段 3 第十四轮：登录失败限流与锁定（防暴力破解）

### 本轮完成

- **Identity 限流端口**：`LoginThrottle{Check/RecordFailure/Reset}`；`Service.WithLoginThrottle`。租户登录与平台运营登录都接入：未知用户、错误密码、停用账户、平台账户走租户登录、无租户成员关系均计为失败；成功登录重置计数。
- **锁定语义**：达到阈值返回 `429 TOO_MANY_REQUESTS`（`apperr.TooManyRequests`），响应 `detail.retry_after_seconds`；锁定期间即使密码正确也拒绝（不泄露账号是否存在）；锁定到期自动解除。
- **作用域**：限流键为 `SHA-256(scope|tenant|email)`，租户间互不影响，适配器不存邮箱明文。用户在 A 租户被锁不影响 B 租户同一邮箱。
- **共享状态**：`identity/adapters/postgres.Throttle` 使用 `login_throttles` 表（迁移 0017）与 `SELECT ... FOR UPDATE`，多副本共享失败计数；内存实现供开发/测试。`cmd/api` 两种模式都装配（阈值 5 次 / 15 分钟窗口 / 15 分钟锁定）。
- **测试**：阈值锁定与 429 码/明细、锁定期间正确密码仍被拒、锁定到期恢复、成功登录重置计数、租户/平台两个入口、限流键租户隔离且为哈希；真实 PostgreSQL 下阈值累计、第二个适配器实例看到同一锁、过期重启窗口、Reset；HTTP 层 429 与不签发 cookie。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 登录与平台登录可无限次尝试，无暴力破解防护 | 失败计数 + 阈值锁定 + 429 |
| 2 | 多副本部署下进程内计数会被绕过 | PostgreSQL 共享 `login_throttles` 表 + 行锁 |
| 3 | 限流维度未区分租户，可能被用来锁死跨租户同一邮箱 | 键含租户，且不同租户独立 |
| 4 | 适配器可能保存邮箱明文 | 键为 SHA-256 哈希 |
| 5 | 锁定期间返回 401 会让攻击者继续尝试 | 返回 429 + `retry_after_seconds` |

### 本轮验证

- 默认构建：**24** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **144** 个、测试函数 **211** 个。
- `-tags pgtest -p 1`：**28** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增：登录限流（内存、PG、服务层、HTTP）。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 限流是 Identity 认证策略，端口可替换 |
| 不变式与状态机 | 19/20 | 失败→锁定→到期/重置状态明确 |
| 租户与安全 | 20/20 | 租户隔离的限流键；无账号枚举；多副本共享锁 |
| 事件与一致性 | 19/20 | 计数在 PG 事务内原子更新；成功登录清空 |
| 错误与契约 | 19/20 | 429 + retry hint，其他凭据错误保持 401 |
| 可测试性 | 20/20 | 211 个测试；内存/PG/服务/HTTP 四层覆盖 |
| 工程/可维护性 | 19/20 | 策略参数集中在装配点；迁移只增不改 |
| **总分** | **96/100** | 认证暴力破解防护落地 |

## 4.18 阶段 3 第十五轮：Prometheus 指标（HTTP / 事件 / outbox / panic）与指标端点保护

### 本轮完成

- **零依赖指标注册表**：`platform/metrics` 计数器/仪表/直方图，渲染 Prometheus 文本格式 0.0.4；标签值转义；桶排序；确定性输出顺序。无第三方依赖。
- **HTTP 指标**：中间件记录 `ios_http_requests_total{method,route,status}` 与 `ios_http_request_duration_seconds{method,route}`（默认桶 5ms–10s）；panic 计数 `ios_panics_total`。
- **路由标签有界**：`routeLabel` 把 ID 段替换为 `{id}`，动作段白名单外折叠为 `{action}`，未知路径折叠为 `/api/{segment}`/`other`；**不把租户、用户、邮箱或路径中的任意值作为标签**。
- **事件指标**：审计消费者记录 `ios_events_consumed_total{event}` 与 `ios_events_failed_total{event}`（只有事件名，无租户/用户标签）。
- **outbox 队列深度**：`outbox.PendingCount`（PostgreSQL dispatcher 角色统计待投递数，排除死信）；`/metrics` 抓取前刷新 `ios_outbox_pending` 仪表；不支持该扩展的存储返回 -1（不伪造数字）。
- **端点保护**：设置 `METRICS_TOKEN` 时要求 `Authorization: Bearer <token>`（常量时间比较）；未设置时要求平台管理员会话；匿名与租户会话均 401。`cmd/api` 装配注册表、收集器与指标端点。
- **测试**：指标渲染（计数器、仪表、直方图累计桶/sum/count、标签转义、桶排序）；鉴权矩阵（匿名、租户会话、平台会话、Bearer 正确/错误/缺头）；路由标签有界（含 ID 不泄露）；HTTP 指标记录；指标不泄露请求密钥；outbox PendingCount（内存不支持返回 -1、真实 PostgreSQL 投递后减少）；进程冒烟（PostgreSQL 模式抓取返回文本、含 outbox 仪表、无凭据 401）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 无指标输出，无法监控请求量、延迟、错误、积压 | 零依赖 Prometheus 注册表与 HTTP 中间件 |
| 2 | 指标若使用原始路径会泄露 ID 并造成基数爆炸 | 路由模板化 + 动作白名单 |
| 3 | 指标端点匿名暴露会泄露运行信息 | Bearer token / 平台会话两种鉴权模式 |
| 4 | outbox 积压无法观测 | `PendingCount` + 抓取前刷新仪表 |
| 5 | 事件处理失败不可见 | consumed/failed 计数器 |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **149** 个、测试函数 **221** 个。
- `-tags pgtest -p 1`：**29** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。
- 进程冒烟：PostgreSQL 持久化模式下 `/api/ready` 200、`/metrics` 带 Bearer 200（文本格式，含 `ios_outbox_pending 0`）、无凭据 401。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 指标在 platform/transport；领域不依赖 |
| 不变式与状态机 | 19/20 | 无变化 |
| 租户与安全 | 20/20 | 端点鉴权；标签无租户/用户/邮箱；密钥不进指标 |
| 事件与一致性 | 19/20 | 事件成功/失败计数；outbox 深度来自真实存储 |
| 错误与契约 | 19/20 | 不支持 PendingCount 返回 -1；鉴权失败 401 |
| 可测试性 | 20/20 | 221 个测试；渲染、鉴权、基数、PG 深度均覆盖 |
| 工程/可维护性 | 19/20 | 无第三方依赖；抓取前刷新限时 2s |
| **总分** | **96/100** | 可观测性闭环（日志 + 就绪 + 指标） |

## 4.19 阶段 3 第十六轮：招聘生命周期用例补全（职位暂停/恢复/关闭、Offer 撤回/修改、投递闸门）

### 本轮完成

- **职位生命周期用例**：`PauseJob` / `ResumeJob` / `CloseJob` 三个应用用例（管理员或招聘官；状态机在领域层守卫）。领域 `Pause` / `Resume` 现在分别发出 `recruiting.job_paused` / `recruiting.job_resumed` 事件，进入审计链。
- **投递闸门**：`CreateApplication` 检查职位状态，`paused` 与 `closed` 职位拒绝新申请（409）；草稿/已审批但未发布的职位仍可登记寻访候选人（与 Node 既有产品行为保持一致，避免破坏已有从源头收集候选人的流程）。
- **Offer 撤回与修改**：`WithdrawOffer`（草稿/待审批/已批准/已发送可撤回，已接受/已拒绝不可撤回）与 `UpdateOffer`（仅草稿可改，修改后需重新提交审批）。
- **HTTP 路由**：`POST /api/jobs/{id}/pause|resume|close`、`POST /api/offers/{id}/withdraw|update`；API Key scope 映射同步（`jobs:write` / `offers:write`，审批仍 human-only）。
- **测试**：暂停后投递 409、重复暂停 409、恢复后可投递、关闭终态不可恢复；角色边界（面试官 403）与租户隔离；Offer 草稿修改、提交后不可修改、待审批可撤回、撤回后不可接受；HTTP 层全链路与 Offer 修改/撤回；JSON 字段校验。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 领域有 Pause/Resume/Close 但应用层与 HTTP 从未暴露，职位无法下线/关闭 | 三个应用用例 + HTTP 路由 + scope 映射 |
| 2 | Pause/Resume 无领域事件，审计链看不到职位下线/恢复 | 领域发 `job_paused` / `job_resumed` |
| 3 | 暂停/关闭的职位仍可投递申请 | `CreateApplication` 状态闸门 |
| 4 | 领域有 Offer.Withdraw/Update 但应用层与 HTTP 未暴露 | `WithdrawOffer` / `UpdateOffer` + HTTP 路由 |
| 5 | 修改职位状态无角色/租户测试覆盖 | 岗位/租户/角色测试 |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **151** 个、测试函数 **227** 个。
- `-tags pgtest -p 1`：**29** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。本轮无新迁移。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 状态迁移由领域守卫，应用层只编排 |
| 不变式与状态机 | 20/20 | 暂停/恢复/关闭/撤回/修改全部有明确非法迁移 |
| 租户与安全 | 20/20 | 角色与租户边界测试覆盖；机器 scope 同步 |
| 事件与一致性 | 19/20 | 新增状态事件进入既有 outbox→审计链 |
| 错误与契约 | 19/20 | 冲突 409、权限 403、未知动作 404 |
| 可测试性 | 20/20 | 227 个测试；领域/应用/HTTP 三层覆盖 |
| 工程/可维护性 | 19/20 | 复用既有用例模式；无新迁移 |
| **总分** | **96/100** | 招聘主流程用例闭环 |

## 4.20 阶段 3 第十七轮：会话/登录限流清理（维护角色与 `cmd/maintenance`）

### 本轮完成

- **问题**：`auth_sessions`、`platform_sessions`、`login_throttles` 只增不减。登出只标记 revoked，过期的会话行永久保留；Node 版的已知缺口「`auth_sessions` 过期行不会主动清理」在 Go 生产路径同样存在。
- **维护角色 `ios_janitor`**（迁移 0018）：仅 `SELECT, DELETE` 于两张会话表和 `login_throttles`；RLS 策略只暴露「已过期或已吊销」的行——维护凭据即使泄露也读不到有效会话；无任何租户业务表权限（测试验证不能读/删 `jobs`）。`cmd/pgsetup` 创建本地登录角色并授权。
- **清理实现**：`identity/adapters/postgres.Janitor.Purge` 在一个事务中删除死会话、平台会话、过期限流行；三层保护：角色权限 + RLS 死行策略 + 查询自带宽限期（默认过期/吊销 30 天、限流 30 天）；参数缺失或位于未来时在任何删除前拒绝；任一步失败回滚。
- **运维命令**：`cmd/maintenance`，`POSTGRES_MAINTENANCE_DSN`（janitor 角色）+ `MAINT_SESSIONS_EXPIRED_DAYS` / `MAINT_SESSIONS_REVOKED_DAYS` / `MAINT_LOGIN_THROTTLE_DAYS`（默认 30）；只输出计数与截点，不输出会话/账号标识。可以交给 Kubernetes CronJob 或系统计划任务运行。
- **测试**：janitor 可删跨租户过期与已吊销会话、看不到有效会话（RLS 验证）、宽限期内不删、平台会话与限流行清理、新鲜限流行保留、无业务表访问、选项校验；真实 PostgreSQL 16.9 下运行，并用命令实际执行一次清理（0 行，输出计数与截点）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 登录会话永久累积，过期/吊销行无人清理 | 维护角色 + 事务化清理 + 定时命令 |
| 2 | 若用应用角色清理，需要放宽 RLS 或能读有效会话 | 专用 janitor 角色，仅死行可见可删 |
| 3 | 若按「现在」删除，时钟偏差可能删掉刚失效仍需排查的会话 | 宽限期（默认 30 天），并可在配置中调整 |
| 4 | 清理参数缺失/异常可能误删 | 选项必填且拒绝未来时间；事务回滚 |
| 5 | Node 版已知缺口被带入 Go 生产路径 | 本轮关闭该项 |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **154** 个、测试函数 **231** 个。
- `-tags pgtest -p 1`：**29** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。
- `cmd/maintenance` 冒烟：以 janitor 角色连接并执行，输出计数与截点。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 清理属于 Identity 适配器/运维，不污染领域 |
| 不变式与状态机 | 19/20 | 只删已失效会话；有效会话有测试保护 |
| 租户与安全 | 20/20 | 最小权限角色、RLS 死行策略、无业务表权限 |
| 事件与一致性 | 19/20 | 单事务删除；失败回滚可重跑 |
| 错误与契约 | 19/20 | 参数校验先于删除；仅日志计数 |
| 可测试性 | 20/20 | 231 个测试；PG 层验证 RLS 死行隔离与宽限期 |
| 工程/可维护性 | 19/20 | 可调度命令、配置项明确、无新依赖 |
| **总分** | **96/100** | 数据增长与过期凭据清理闭环 |

## 4.21 阶段 3 第十八轮：租户成员管理（列表、改角色、停用/恢复）与身份事件入审计

### 本轮完成

- **领域补全**：`Membership.Reactivate`（停用状态可恢复；之前的 `Deactivate` 只有去路没有回路，成员一旦停用只能删除）。发 `identity.membership_reactivated` 事件。
- **仓储端口**：`FindMembershipByID`、`ListMemberships`（含停用成员）；内存与 PostgreSQL 都实现。跨租户成员按 NOT_FOUND 处理（RLS + 租户条件双保险）。
- **应用用例**：`ListMembers`（管理员与招聘官可看全队；面试官、观察员、审计员只看自己）、`ChangeMemberRole`、`DeactivateMember`、`ReactivateMember`。不变量：租户必须始终保留至少一个活跃管理员；管理员不能停用自己。
- **HTTP**：`GET/POST /api/members`、`POST /api/members/{id}/{role|deactivate|reactivate}`；响应不含密码哈希、MFA 密钥或会话材料。API Key 不授予任何 `/api/members` scope（fail-closed），机器凭据无法枚举或管理成员。
- **身份事件入审计**：`identity.WithEventBus` 把成员创建、改角色、停用、恢复、API Key 创建/吊销发布到 outbox；`cmd/api` 已装配。审计 `metadata` 增加 `from`/`to` 字段，记录角色变化的前后值。存量问题：Identity 的领域事件此前已经定义但从未发布，审计链看不到任何成员管理或 API Key 操作。
- **测试**：领域（恢复/重复恢复/角色改变）、应用（列表角色可见性、改角色与最后管理员不变量、停用后无法登录、恢复后复用同一成员可登录、管理员不能自停用、机器不能创建成员、跨租户 NOT_FOUND、事件发布计数）；真实 PostgreSQL（生命周期、事件发布带 actor 元数据）；HTTP 层（管理员/招聘官/面试官/机器凭据权限矩阵、停用后既有会话立即失效、恢复后可登录）。进程冒烟：持久化模式下创建成员 201，审计列表出现 `membership_created` 与角色值。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 成员无法在租户内管理（无列表、无改角色、无停用/恢复用例与 HTTP） | 列表/改角色/停用/恢复用例 + HTTP 路由 |
| 2 | 成员停用后只能删除，无法恢复 | 领域 `Reactivate` + 用例 + 路由 |
| 3 | 可能停用或降级最后一个管理员，导致租户失去管理能力 | 最后活跃管理员不变量（409） |
| 4 | 管理员可能误停用自己 | 自停用拒绝（409） |
| 5 | 身份领域事件已定义但从未发布，审计链看不到成员与 API Key 操作 | `WithEventBus` + outbox 发布，`cmd/api` 装配 |
| 6 | 角色变化在审计 metadata 中没有前后值 | 白名单增加 `from`/`to` |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **159** 个、测试函数 **240** 个。
- `-tags pgtest -p 1`：**29** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。本轮无新迁移。
- Node 旧系统回归：38/38 通过。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 20/20 | 成员状态机完整（创建/改角色/停用/恢复）；领域无框架依赖 |
| 不变式与状态机 | 20/20 | 最后管理员、自停用、重复恢复均有明确拒绝 |
| 租户与安全 | 20/20 | RLS + 租户条件；跨租户 NOT_FOUND；机器凭据无权限 |
| 事件与一致性 | 19/20 | 身份事件进入 outbox→审计；审计与状态变更非同一事务（既有约定） |
| 错误与契约 | 19/20 | 403/404/409/400 语义清晰；响应不含敏感字段 |
| 可测试性 | 20/20 | 240 个测试；领域/应用/HTTP/PG/冒烟五层 |
| 工程/可维护性 | 19/20 | 复用既有事件与端口模式；无新依赖 |
| **总分** | **97/100** | 团队管理闭环，补齐身份事件审计 |

## 4.22 阶段 3 第十九轮：面试转录持久化与引文核验闭环（`transcripts`、证据只信库内文本、撤回级联）

### 本轮完成

- **领域**：新增 `Transcript` 聚合（按会话版本化；段落带说话人/起止毫秒/置信度/文本；`Text()` 是引文核验的唯一来源；段落校验空文本、负时长、置信度越界、数量上限）；`NewTranscript` 发出 `interview.transcript_added`（payload 只含会话/转录 id、版本、段落数，不含文本）。`TranscriptRepository` 端口：`NextNumber`、`Save`、`LatestBySession`、`DeleteBySession`。
- **应用**：`AddTranscript`（管理员/招聘官；要求当前会话已授予 `transcribe` 目的；版本号由服务端按会话递增，调用方不能覆盖；发出事件）；`LatestTranscript`（任意租户成员；跨租户 NOT_FOUND）；`PurgeTranscripts`（系统反应，撤回同意级联）。HTTP：`GET/POST /api/interviews/{id}/transcript`。
- **证据闭环**：Evidence 新增端口 `TranscriptReader`；`AttachAIDraft` 在装配了读取器时忽略请求体中的 `transcript_text`，改为读取该会话最新转录校验引文；无转录时拒绝（不再能用自带的“转录文本”自证）。HTTP 层删除 `transcript_text` 字段。删除的只是“调用方可定义核验文本”的入口，校验规则未放宽。
- **撤回级联**：`interview.consent_withdrawn` 处理现在先清理评分卡、再清理全部转录版本（幂等，失败由 outbox 重试）。与被撤回同意相关的候选人语音不再保留；审计只保留撤回记录与转录事件元数据（无文本）。
- **存储**：迁移 0019 建 `transcripts`（JSONB 段落、版本唯一、RLS 强制、租户隔离）；PostgreSQL 实现用行锁串行化同一会话的版本分配；内存实现同语义。`cmd/api` 与集成组合根的三种模式均装配转录仓储与读取器。
- **测试**：领域（段落校验/排序/文本拼接/错误）；应用（版本递增与 latest、`transcribe` 同意门禁、跨租户、角色边界、事件不含语音）；集成（无转录不得附加 AI 证据、调用方伪造转录被忽略、库内引文通过、新版本取代旧版本、撤回同时清理转录与评分卡并保留审计、跨租户不受影响）；PostgreSQL 适配器（版本递增、跨租户不可见、外键/RLS 拒绝跨租户会话引用、删除后版本归 1）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 引文核验只对请求体自带的文本做匹配，调用方可伪造“转录”使任意引文通过 | 转录持久化；证据读取库内最新转录做核验 |
| 2 | 无转录保存，无法追溯证据来自哪一版转录 | 版本化转录 + 唯一约束 + latest 读取 |
| 3 | 撤回同意只删评分卡，候选人语音文本仍保留 | 撤回级联清理全部转录版本 |
| 4 | 并发转写可能产生相同版本号 | 会话行锁 + 唯一约束 |
| 5 | 转录事件/审计可能夹带语音文本 | payload 只含 id 与段落数；审计白名单无 text |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **168** 个、测试函数 **250** 个。
- `-tags pgtest -p 1`：**30** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增迁移 0019。
- Node 旧系统回归：38/38 通过。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 20/20 | Transcript 独立聚合；证据只依赖窄读取端口 |
| 不变式与状态机 | 19/20 | 版本唯一、转录不可变、同意门禁；无转录时拒绝 AI 证据 |
| 租户与安全 | 20/20 | RLS + 外键 + 读取按租户；事件/审计不含文本 |
| 事件与一致性 | 19/20 | 版本锁防并发；撤回级联幂等可重试 |
| 错误与契约 | 19/20 | 403（缺少同意）、409（无转录）、404（无转录记录）语义明确 |
| 可测试性 | 20/20 | 250 个测试；领域/应用/集成/HTTP/PG 五层 |
| 工程/可维护性 | 19/20 | 复用端口与迁移约定；无新依赖 |
| **总分** | **97/100** | 证据链从“自证”变为“对库核验” |

## 4.23 阶段 3 第二十轮：评分标准（Rubric）持久化、版本化与评分卡绑定真实版本

### 本轮完成

- **领域补全**：`Rubric` 领域模型此前已有（版本化、锚点 1–5），但缺少 `CreatedAt/UpdatedAt` 访问器和仓储端口，实际上**从未被持久化或暴露**。新增 `Rubric.CreatedAt/UpdatedAt` 与 `RubricRepository` 端口（`Save/FindByID/List`）。
- **应用用例**：`CreateRubric`（管理员/招聘官；至少 1 个能力项、锚点完整 1–5、能力项 id 唯一、名称 ≤120 字）、`GetRubric`、`ListRubrics`、`AddRubricVersion`（追加不可变版本；旧版本内容永不修改）、`CompetencyIDs(rubricID, version)`（供 Evidence 窄端口使用）。发布 `interview.rubric_created` / `interview.rubric_version_added` 到审计链。
- **证据闭环（关键缺陷）**：`Evidence.CreateDraft` 过去直接使用请求体里的 `rubric_id/rubric_version/competency_ids`——可以创建任何虚构评分卡（不存在的 rubric、任意 "competency" 均可入库），评估与 rubric 之间没有任何真实约束。现在 Evidence 通过窄端口 `RubricReader` 解析被锁定版本的能力项，**请求中的每个 competency 必须属于该真实版本**；rubric/版本不存在 → 404；能力项不在版本内 → 400；跨租户 → NOT_FOUND。
- **HTTP**：`GET/POST /api/rubrics`、`GET /api/rubrics/{id}`、`POST /api/rubrics/{id}/versions`；锚点键校验为整数 1–5；响应包含各版本完整能力项与锚点。API Key 未授予 `/api/rubrics` scope（fail-closed）——机器凭据无法读取或定义评分标准。
- **存储**：复用既有 `rubrics` 表（JSONB `versions` + 乐观锁 `version` 列，RLS 已在 0001 启用），无新迁移。PostgreSQL 适配器强制版本只追加（比较已有版本 id 与能力项数量，落库用乐观锁；upsert 未影响任何行时返回冲突，而不是假装成功）；内存适配器同语义。`cmd/api` 三种组合模式均已装配。
- **测试**：领域（能力校验、空/重复/缺锚点、版本追加与旧版本不变、`FindVersion`）；PG 适配器（读写、锚点回环、追加版本、旧聚合保存冲突、跨租户读与列表）；应用/集成（用例全链路、未知 rubric/版本 404、虚构能力项 400、跨租户拒绝、租户内成功）；HTTP（创建/列表/详情/版本追加、版本 1 内容不变、评分卡绑定版本 1 拒 c2、版本 2 接受 c2、未知 rubric/版本 404、面试官 403、管理员 201、非法 rubric 400、API Key 403）；冒烟（内存模式创建/列表 rubric）。
- **测试夹具修复**：所有既有集成/HTTP 测试此前用 "rub_1"/"rub_pg" 这类虚假 rubric id 创建评分卡——本轮先在测试中通过真实用例创建 rubric，再绑定；这是测试真实性的重要修正（以前这些测试通过只是因为校验缺失）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Rubric 领域模型存在但从未持久化/暴露，评分卡可引用任意不存在的 rubric 与能力项 | `RubricRepository` + 应用用例 + HTTP + 三种组合根装配 |
| 2 | 评分卡 `competency_ids` 完全信任请求体，可以凭空捏造能力项 | 证据通过 `RubricReader` 校验能力项必须属于被锁定版本 |
| 3 | Rubric 无时间戳访问器/仓储，无法持久化 | 补充访问器与端口；复用既有 `rubrics` 表 |
| 4 | Rubric 版本可能被覆盖（历史评分卡失真） | 适配器实现只追加校验 + 乐观锁；旧版本不可变 |
| 5 | Rubric POST 未校验锚点键（非 1–5 静默丢弃） | HTTP 层键必须是整数，领域层校验 1–5 齐全 |
| 6 | 既有测试用虚假评分卡夹具掩盖了第 1、2 项缺陷 | 测试改为先建真实 rubric 再评分（测试真实性修正） |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **179** 个、测试函数 **256** 个。
- `-tags pgtest -p 1`：**30** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。无新迁移（复用 0001 的 `rubrics` 表）。
- Node 旧系统回归：38/38 通过。
- 进程冒烟（内存模式）：管理员创建 rubric 201，列表 200。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 20/20 | Rubric 独立聚合；证据仅依赖窄读取端口 |
| 不变式与状态机 | 20/20 | 版本只追加、锚点齐全、能力项唯一；评分卡只能绑定真实版本 |
| 租户与安全 | 20/20 | RLS + 租户条件；机器凭据无 scope |
| 事件与一致性 | 19/20 | rubric 事件进入 outbox/审计；乐观锁防并发覆盖 |
| 错误与契约 | 19/20 | 404/400/403 语义明确；无静默失败 |
| 可测试性 | 20/20 | 256 个测试；领域/适配器/应用/集成/HTTP/冒烟六层 |
| 工程/可维护性 | 19/20 | 复用既有表结构；无新依赖 |
| **总分** | **97/100** | 评分标准与评分卡的绑定闭环，测试夹具真实性修正 |

## 4.24 阶段 3 第二十一轮：面试会话生命周期用例与内容可见性（拒绝同意/开始评审/完成/取消、观察员撤销、角色可见性）

### 本轮完成

- **补齐应用用例**：`DeclineConsent`、`StartReview`、`Complete`、`Cancel` 此前只有领域方法、**应用层与 HTTP 从未暴露**——会话一旦创建就无法拒绝同意、进入人工评审、完成或取消（领域状态机只能通过领域测试触达）。现在四个用例都经过 `auth.Guard`（管理员/招聘官）并发布既有领域事件；HTTP 新增 `POST /api/interviews/{id}/decline|start-review|complete|cancel`。
- **观察员撤销**：`Session.RemoveObserver` 改为返回是否真的移除了授权，成功时更新 `updatedAt` 并发出 `interview.observer_removed`（此前只静默改切片、无事件、无时间戳，且闭会后仍可改动观察员列表）。新增应用用例 `RemoveObserver`（管理员/招聘官；不存在 → 404）与 `POST/DELETE /api/interviews/{id}/observers`（POST 复用 `AddObserver`，DELETE 支持 query 或 body）。`AddObserver` 同样补上 HTTP 入口。
- **内容可见性（真实安全缺口）**：`ListSessions` 此前对**所有**已认证租户成员返回全部会话——观察员能看到未被邀请的会话、审计员能看到面试内容、面试官能看到别人主导的会话，与 Node 产品既有规则（审计员不读内容、观察员仅被授权的会话、面试官仅自己主导的）不一致。现在按角色过滤：`auditor` → 空；`observer` → 仅被加入的会话；`interviewer` → 仅自己主导；`admin`/`recruiter` → 全租户。`LatestTranscript` 应用同样可见性（审计员 403、未授权观察员 403），`ConsentFor` 保持内部窄端口用途（证据同意闸门使用）。
- **机器凭据 scope**：`interviews:write` 覆盖 decline/start-review/complete/cancel/observers/transcript 写；`transcript` 读要求 `interviews:read`。
- **测试**：应用层（生命周期用例、非法迁移 409、完成/取消终态、观察员增删与权限/租户边界、角色可见性矩阵、审计员读转录被拒）；HTTP 层（decline→start-review→complete、取消后完成 409、完成会话拒绝观察员变更、观察员撤销与重复撤销 404、观察员列表可见性）；冒烟（内存模式创建→decline→start-review→complete 全链路 200）。
- **测试真实性说明**：新增观察员可见性测试时发现会话观察员字段存的是 user_id 而非会员 id，修正测试用真实用户 id。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 会话无法拒绝同意/开始评审/完成/取消：应用层与 HTTP 缺失，状态机只能经领域测试触达 | 四个应用用例 + HTTP 路由 |
| 2 | `ListSessions` 对所有成员返回全部会话；观察员/审计员/面试官越权可见 | 按角色过滤可见性（与 Node 产品规则对齐） |
| 3 | `LatestTranscript` 未做角色可见性校验，审计员可读面试内容 | 与列表同一可见性规则 |
| 4 | 观察员只能加不能撤；撤销无事件、无时间戳、闭会后仍可改 | `RemoveObserver` 返回状态 + 事件 + 时间戳；用例与 HTTP |
| 5 | 观察员/会话增删的 HTTP 入口缺失（只能直接调用应用层） | `POST/DELETE /api/interviews/{id}/observers` |
| 6 | 机器 scope 未覆盖新增路由 | 映射更新；转录读要求 `interviews:read` |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **181** 个、测试函数 **261** 个。
- `-tags pgtest -p 1`：**30** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。无新迁移。
- Node 旧系统回归：38/38 通过。
- 进程冒烟（内存模式）：创建 201 → decline 200（state=declined）→ start-review 200（in_review）→ complete 200（completed）。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 状态迁移复用领域方法；应用层只编排 |
| 不变式与状态机 | 20/20 | 终态拒绝变更；非法迁移 409；闭会后不能改观察员 |
| 租户与安全 | 20/20 | 按角色内容可见性；审计员不读内容；跨租户 NOT_FOUND |
| 事件与一致性 | 19/20 | 生命周期与观察员撤销均进入既有事件/审计链 |
| 错误与契约 | 20/20 | 409/404/403 明确；观察员撤销幂等结果可区分 |
| 可测试性 | 20/20 | 261 个测试；领域/应用/HTTP/冒烟四层；可见性矩阵 |
| 工程/可维护性 | 19/20 | 复用现有路由与 scope 模式；无新依赖 |
| **总分** | **97/100** | 面试会话全生命周期闭环与内容可见性 |

## 4.25 阶段 3 第二十二轮：评分卡读模型与角色复核、每会话唯一评分卡、Agent Run 读模型与读取 scope

### 本轮完成

- **评分卡读模型（真实缺口）**：评分卡之前只能创建和修改，**无法读回**——`EvidenceView` 不含 rubric/版本/评分摘要/提交人，`ItemView` 只有 4 个字段（能力项 id、人工分、是否已复核、AI 分），AI 证据引文、AI 评论、人工评论、复核人、复核时间、人工证据引文全都读不到。产品文档明确写"人工逐项复核"需要看到证据引文与时间戳，但 API 无法提供，复核只能是盲评。现在 `EvaluationView` 补齐 rubric/版本/摘要/提交人/提交时间，`ItemView` 补齐 AI/人工评论、复核人、复核时间、两组证据引文（文本/时间戳/说话人/置信度/来源）。新增 `Evidence.GetEvaluation` 应用用例与 `GET /api/evaluations/{id}`。
- **评分卡角色边界（真实安全缺口）**：`ReviewItem`/`Submit` 此前只允许 admin/recruiter，**面试官无法复核自己主导的面试**——而 Node 产品与 README 都明确"面试官：人工复核"。同时读路径对审计员/未授权观察员不设防。现在通过新窄端口 `SessionAccess`（Interview 实现 `CanReadSession`/`CanWriteSession`）复用面试可见性规则：admin/recruiter 全租户；面试官仅自己主导的会话可读可复核；观察员仅被授权的会话可读、不可复核；审计员不读面试内容；跨租户 NOT_FOUND。AI 起草仍限 admin/recruiter（保持"AI 草稿由招聘侧触发"），复核与提交开放给主导面试官。
- **每会话唯一评分卡（真实不变式缺口）**：Node 产品对同一会话第二次评估返回 `409 EVALUATION_EXISTS`，Go 只有写没有查，同一会话可生成多张互相冲突的评分卡（甚至覆盖已提交的评分卡再起草）。现在应用层先查 `FindBySession` 并返回 `409 EVALUATION_EXISTS`（保持 Node 机器码）；新增迁移 **0020** 的唯一索引 `uq_evaluations_tenant_session` 保证并发与直接 SQL 下同样成立；PG 适配器把唯一冲突映射为领域 `ErrEvaluationExists`；撤回同意仍会删除评分卡，重新同意后可新建。内存适配器同语义。
- **Agent run 读模型（真实缺口）**：run 之前只能创建/执行/审批，**无法读回**（`RunView` 只有 5 个字段，没有输出、模型、用量、步骤、审批记录），HTTP 只有 POST。现在 `RunView` 补齐输出引用/输出 JSON/provider/model/token 用量/创建人/审批人/驳回人/决策时间/步骤/时间戳；新增 `ListRuns`、`GetRun` 应用用例与 `GET /api/agent-runs`、`GET /api/agent-runs/{id}`。访问规则与 Node 一致：admin/recruiter/auditor 可读（审计员只读），面试官与观察员 403。
- **读取 scope 分离**：评分卡与 agent run 的读端点是新的机器可访问面。新增 `evaluations:read`、`agent:read` 两个 scope（与写 scope 分离，写 key 不能读），scope 映射 fail-closed，未知路由继续拒绝。`GET /api/evaluations/{id}` 需 `evaluations:read`，`GET /api/agent-runs[/{id}]` 需 `agent:read`。
- **测试**：Evidence 应用层（读模型暴露证据/复核/提交、未认证 fail-closed、每会话唯一 + 撤回后可重建、跨租户 NOND）；Interview 层 `CanReadSession/CanWriteSession`；组合根可见性矩阵（主导面试官读/复核成功、其他面试官 403、审计员 403、观察员未授权 403→授权后可读但不可复核、admin/recruiter 可读）；组合根唯一评分卡（409 + 首次卡片不变 + 撤回重建）；Agent 应用层读模型与角色边界、跨租户；PG 适配器唯一索引（重复插入映射、同聚合更新仍可、撤回后可重建、跨租户隔离）；HTTP 端到端读/复核/提交 + 角色矩阵 + 机器读 scope 分离；App 冒烟（创建评分卡 201、读取 200 带 rubric 与 items、第二张 409、agent runs 200）。
- **迁移编码问题**：0020 由 PowerShell 写入时带了 UTF-8 BOM，PostgreSQL 报 `syntax error at or near "\ufeff"`，导致全部 PG 测试失败。改为无 BOM UTF-8 后通过；并对本轮改动的全部 `.go`/`.sql` 做了 BOM 扫描（0 个）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 评分卡无法读回：引文、评论、复核人、提交记录全部不可见，人工复核只能盲评 | 扩展 `EvaluationView`/`ItemView`，新增 `GetEvaluation` 与 `GET /api/evaluations/{id}` |
| 2 | 面试官不能复核自己主导的面试（与产品文档/README 冲突），读路径对审计员/观察员不设防 | 新 `SessionAccess` 窄端口沿用面试可见性；读/复核/提交按角色与主导关系授权 |
| 3 | 同一会话可有多张冲突评分卡；已提交评分卡可再起草 | 应用层 409 `EVALUATION_EXISTS` + 迁移 0020 唯一索引 + PG 冲突映射 |
| 4 | Agent run 只有写没有读，输出/用量/审批记录不可见 | `RunView` 扩展 + `ListRuns`/`GetRun` + GET 路由 |
| 5 | 新读端点没有机器 scope，写 key 读不到、读 key 也不存在 | 新增 `evaluations:read`、`agent:read`，与写分离并 fail-closed |
| 6 | 迁移文件 BOM 导致 PostgreSQL 全量迁移失败 | 无 BOM UTF-8；全仓库改动文件 BOM 扫描 |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **189** 个、测试函数 **271** 个。
- `-tags pgtest -p 1`：**31** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增迁移 0020。
- Node 旧系统回归：**38/38** 通过。
- 进程冒烟（内存模式）：创建评分卡 201 → `GET` 200（rubric + items）→ 第二次创建 409；`GET /api/agent-runs` 200。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 读模型由应用层装配；跨上下文仅窄端口 |
| 不变式与状态机 | 20/20 | 每会话唯一评分卡在应用与数据库双层成立 |
| 租户与安全 | 20/20 | 评分卡沿用面试可见性；新读 scope 独立且 fail-closed |
| 事件与一致性 | 19/20 | 读模型不产生副作用；唯一冲突映射为业务错误 |
| 错误与契约 | 20/20 | 409 `EVALUATION_EXISTS`、403/404 语义明确；机器码与 Node 对齐 |
| 可测试性 | 20/20 | 271 个测试；领域/应用/组合根/PG/HTTP/冒烟六层 |
| 工程/可维护性 | 19/20 | 复用现有端口与路由模式；发现并修正迁移编码问题 |
| **总分** | **97/100** | 评分卡与 Agent 可读、可审，并强化了不变量 |

## 4.26 阶段 3 第二十三轮：Billing 套餐目录、订阅与发票/收款闭环（HTTP 暴露 + 商业权限分离 + 目录只读不变式）

### 本轮完成

- **套餐目录（此前不存在）**：Billing 领域早有 `Plan` 结构但**没有任何目录**——`CreateSubscription` 接受调用方随便写的 `plan_id`（测试里的 `plan_pro`），租户可以订阅一个不存在的套餐，也可以堆叠多个活跃订阅。现在新增迁移 **0021** 的 `plans` 表（全局商业数据，7 个套餐与 Node `PLAN_SEEDS` 一致），应用内存模式用同一份 `DefaultPlanCatalog`；`planFor` 强制订阅必须引用目录内套餐。
- **订阅与账期不变式**：迁移 0021 增加部分唯一索引 `uq_subscriptions_active_tenant`（每租户一个活跃订阅，已取消的历史保留）和 `uq_invoices_tenant_period`（每租户每账期一张发票）。应用层先查后写返回 409；PG 适配器把唯一冲突映射为领域错误。发票按周期幂等生成（重复生成返回同一张）。
- **商业权限分离（真实安全缺口）**：此前租户管理员可以自己调用 `CreateSubscription`（给自己开任意套餐）和 `CreateInvoice`（自己定价）。现在补齐平台控制面用例：`PlatformListPlans`、`PlatformAssignSubscription`、`PlatformCancelSubscription`、`PlatformGenerateInvoice`（价格来自目录，月付为年价 1/12 四舍五入到分，超出套餐 AI 小时按每超额小时 120 元）、`PlatformMarkInvoicePaid`、`PlatformListInvoices`、`PlatformGetInvoice`、`PlatformTenantBilling`。租户侧只保留读取自己的账单与发起/查看支付意图。
- **HTTP 端到端**：租户 `GET /api/billing`（管理员/招聘官可读；观察员/面试官/审计员 403）、`GET /api/invoices/{id}`、`POST /api/invoices/{id}/payment-intents`、`GET /api/payment-intents`、`POST /api/payment-intents/{id}/confirm`（仅管理员）；平台 `GET /api/platform/plans`、`GET /api/platform/tenants/{id}/billing`、`POST /api/platform/tenants/{id}/subscription`、`POST /api/platform/tenants/{id}/subscription/cancel`、`POST /api/platform/tenants/{id}/invoice`、`GET /api/platform/invoices?tenant=`、`GET /api/platform/invoices/{id}?tenant=`、`POST /api/platform/invoices/{id}/pay?tenant=`。平台账单必须带已核验的租户参数（沿用"控制面一次只处理一个已核验租户"的规则，不新增跨租户读取路径）；无机器 scope 可达任何账单路由。
- **目录只读与审计只追加（迁移/测试链路修复）**：迁移 0022 重申 `plans` 只允许 `ios_app` SELECT、`audit_logs` 不允许 UPDATE/DELETE。修复过程中发现真实原因：`internal/platform/pgtest/rls_test.go` 为验证 RLS **直接重放 `0001_init.sql`**，绕过迁移记录器，重放其中的 `GRANT ... ON ALL TABLES` 把后建表（`audit_logs`、`plans`）的写权限又授了回去——这是长期存在的隐蔽缺陷（此前只影响 audit_logs，因每次测试后权限被重新放开）。现在该测试改用真实迁移器（`postgres.Migrate`）执行全部迁移，重复运行后权限保持收紧。PG 适配器测试也断言 `ios_app` 不能改目录且不能改审计。
- **测试**：应用层（未知套餐 400、重复活跃订阅 409、取消后再订阅、平台权限校验、发票 6% 税与超额小时计价、周期幂等、月付 1/12 折算）；PG 适配器（目录 7 行、应用角色只读、部分唯一索引拒绝第二条活跃订阅、账期幂等、跨租户隔离、平台标记已付与重复标记冲突）；HTTP（租户账单/发票/支付意图/确认与角色矩阵、机器凭据 403；平台套餐/订阅/发票/收款全链路、租户 cookie 被平台路由拒绝、缺租户参数 400、未知套餐 400、重复订阅 409）；冒烟（`/api/billing` 200、`/api/payment-intents` 200）。
- **迁移编码检查**：新增 0021/0022 均无 BOM（上一轮的 BOM 问题未复现）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 没有套餐目录，`CreateSubscription` 接受任意虚构 plan_id | 迁移 0021 `plans` + 内存目录；`planFor` 校验 |
| 2 | 同一租户可堆叠多个活跃订阅、同一账期可重复出账 | 应用层 409 + 部分唯一索引 `uq_subscriptions_active_tenant`、`uq_invoices_tenant_period` |
| 3 | 租户管理员可自开套餐/自开发票，商业决策未归平台 | 平台控制面用例 + 平台路由；租户只读与支付 |
| 4 | 发票生成/收款/账单查询完全没有 HTTP 入口 | 租户与平台两组路由（含角色与平台 cookie 边界） |
| 5 | `plans` 表被 0001 的全表 GRANT 授予写权限 | 迁移 0022 明确 REVOKE；PG 测试断言只读 |
| 6 | **RLS 测试直接重放 0001，绕过迁移器并重新放开 audit_logs/plans 写权限** | 测试改用真实迁移器执行全部迁移；全量 PG 跑完后再次确认权限收紧 |
| 7 | 平台账单列表可能跨租户读取 | 要求 `tenant` 参数并通过 Tenant 服务核验，账单读取仍在租户 RLS 事务内 |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **197** 个、测试函数 **276** 个。
- `-tags pgtest -p 1`：**31** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增迁移 0021、0022。
- Node 旧系统回归：**38/38** 通过。
- 进程冒烟（内存模式）：`/api/billing` 200、`/api/payment-intents` 200（此前均为 404）。
- 全量 PG 跑完后审计：`plans` 的 INSERT/UPDATE/DELETE 均为 false、`audit_logs` 的 UPDATE/DELETE 为 false，`plan-ai-team` 名称未被篡改。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 价格与目录归平台；计费用例全部经由领域聚合 |
| 不变式与状态机 | 20/20 | 唯一活跃订阅、唯一账期发票在应用与数据库双层成立 |
| 租户与安全 | 20/20 | 账单租户隔离；商业操作平台专属；目录只读；无机器 scope |
| 事件与一致性 | 18/20 | 账期幂等；billing 领域事件仍未接入 outbox 审计（下一轮） |
| 错误与契约 | 20/20 | 400/401/403/404/409 语义稳定；发票 DTO 不再泄露内部字段 |
| 可测试性 | 20/20 | 276 个测试；应用/PG/HTTP/冒烟四层；权限收紧有断言 |
| 工程/可维护性 | 20/20 | 修复 RLS 测试的迁移重放缺陷；迁移与内存目录一致 |
| **总分** | **97/100** | 计费闭环可执行，商业权限与目录不变式成立 |

## 4.27 阶段 3 第二十四轮：账单事件进入审计链；MFA（TOTP）应用用例、登录强制与 HTTP 暴露

### 本轮完成

- **Billing 领域事件接入 outbox/审计链（上轮遗留）**：Billing 聚合早已 `Raise`（订阅创建/取消、发票创建/已付、支付意图创建、支付确认），但服务从未发布——计费写入完全不在审计链里。现在 `Service.WithEventBus` 在**保存成功之后**发布全部事件并清空；发布失败会中止用例（HTTP UnitOfWork 下事务回滚，不会出现"写入成功但审计丢失"）。三种组合根（内存、PG、PG durable）均接入同一 outbox。平台商业操作的事件带平台管理员 actor，进入目标租户的审计链。集成侧 `entityIDOf` 增加 `subscription_id/invoice_id/intent_id/refund_id`，元数据白名单增加 `plan_id/reference/amount_fen`（金额可审计，但不进 entity id）。
- **MFA 应用用例（此前完全缺失）**：领域与数据库已有 `mfa_enabled/mfa_secret`，但没有任何应用用例、HTTP 或登录校验——开了 MFA 也不会生效。现在实现 `MFAStatus`、`BeginMFAEnrollment`（生成 160-bit base32 secret，pending 不激活，返回一次性 secret 与 otpauth URL）、`ConfirmMFAEnrollment`（校验 TOTP 后启用并发布 `identity.mfa_enabled`）、`DisableMFA`（发布 `identity.mfa_disabled`）。API Key 与平台管理员上下文被拒绝管理租户 MFA；未认证 fail-closed。
- **TOTP 自建实现（无第三方依赖）**：RFC 6238（HMAC-SHA1、30 秒、6 位、±1 窗口），与 Node `src/totp.js` 算法一致；对 RFC 6238 官方测试向量（T=59 → 287082、T=1111111109 → 081804）断言通过。恒定时间比较。
- **登录强制 MFA**：`Login` 委托 `LoginWithCode`；启用 MFA 的账号缺少验证码返回 `401 MFA_REQUIRED`、错误验证码返回 `401 MFA_INVALID`，两者都计入登录限流（防止暴力猜 6 位码），且 MFA 检查在密码校验之后，避免未认证者探测账号是否开启 MFA。HTTP `POST /api/auth/login` 接受可选 `mfa_code`。
- **HTTP**：`GET /api/auth/mfa`、`POST /api/auth/mfa/begin`、`POST /api/auth/mfa/confirm`、`POST /api/auth/mfa/disable`；任何已认证的人类租户用户可自助管理自己的 MFA；机器凭据（无 scope）与平台会话不可达。
- **测试**：TOTP（RFC 向量、窗口、畸形输入、secret 唯一性与 base32 字符集）；应用层（begin→错误确认不启用→正确确认启用→无码登录 401 MFA_REQUIRED→错码 401 MFA_INVALID→正确码登录→禁用后恢复密码登录；未开始确认 400；未启用禁用 409；机器/平台/未认证拒绝）；PG 持久化（pending 与 enabled 状态跨实例持久化、新实例强制 MFA、正确码登录）；HTTP（status/begin/confirm/错误确认/缺码与错码登录/正确码登录/机器 403/禁用与重复禁用 409/禁用后密码登录）；组合根账单事件（内存：全部事件含 actor；平台操作归属平台 actor 并进入目标租户链）；PG durable（outbox 落库→Drain→租户审计链含 billing 事件与平台 actor、跨租户不可见）；冒烟（`/api/billing` 200、`/api/auth/mfa` 200 `{"enabled":false}`）。
- 冒烟时顺带确认上一轮 Billing HTTP 路由已在真实进程可用。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Billing 领域事件从未发布，计费操作不在审计链 | `WithEventBus` + 保存后发布 + 失败即中止；三种组合根接入 |
| 2 | 审核/对账看不到订阅、发票、支付事件 | 事件经 outbox 进审计链，带 actor 与租户 |
| 3 | MFA 只有字段没有用例与登录校验（开了等于没开） | 完整应用用例 + TOTP 校验 + 登录强制 |
| 4 | 没有 TOTP 实现与测试向量校验 | 自建 RFC 6238 实现，向量断言通过 |
| 5 | MFA 无 HTTP 入口 | 4 个自助端点；机器/平台不可达 |
| 6 | 登录接口不接受验证码 | 接受 `mfa_code`；MFA_REQUIRED/MFA_INVALID 语义与 Node 对齐 |

### 本轮验证

- 默认构建：**25** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **208** 个、测试函数 **290** 个。
- `-tags pgtest -p 1`：**31** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。无新迁移。
- Node 旧系统回归：**38/38** 通过。
- 进程冒烟（内存模式）：`/api/billing` 200、`/api/auth/mfa` 200 `{"enabled":false}`。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 20/20 | 事件由聚合产生、应用层发布；MFA 状态变化走聚合方法 |
| 不变式与状态机 | 20/20 | 订阅/发票/支付事件与持久化一致；pending secret 不激活 |
| 租户与安全 | 20/20 | 审计按租户；MFA 自服务与机器隔离；登录强制且计入限流 |
| 事件与一致性 | 20/20 | 账单事件进入 outbox→审计链；发布失败中止用例 |
| 错误与契约 | 19/20 | MFA_REQUIRED/MFA_INVALID 对齐 Node；登录 DTO 兼容 |
| 可测试性 | 20/20 | 290 个测试；RFC 向量、内存/PG durable、HTTP、冒烟 |
| 工程/可维护性 | 19/20 | 自建 TOTP 无新依赖；与 Node 算法一致 |
| **总分** | **98/100** | 计费可审计、认证具备真正的两因素 |

## 4.28 阶段 3 第二十五轮：Hiring Memory 第十个上下文（领域/用例/存储/HTTP/Agent 上下文注入）

### 本轮完成

- **缺口定位**：README 与 Node 产品都宣称 "Hiring Memory：公司 Rubric、面试标准、历史决策；租户私有，不跨租户训练"，Node 有 `hiring_memory` 表、4 个 CRUD 接口、并把它注入 Review/Screening/Job Intake 提示词；但 Go 后端**完全没有这个上下文**——AI 提示词只有 `defaultAgentPrompt` 的 kind + inputRef 两行，租户的标准与证据规则无处存放。这是"有灵魂的招聘系统"定位里最实质的一处缺失。
- **新 DDD 上下文 `internal/memory`**（第十个）：
  - 领域：`Memory` 聚合（kind 五类：rubric_standard / interview_principle / decision_pattern / evidence_rule / note；标题 160、正文 4000 按**rune** 计；trim；软停用 active；created/updated 时间；`hiring_memory.created` / `hiring_memory.updated` 领域事件；`Rehydrate` 不产生事件）。未知 kind 直接 400 而非静默降级为 note（有意与 Node 的"默认 note"分歧：调用方 bug 应可见，note 是显式类型）。
  - 应用：`List`（admin/recruiter/auditor）、`Get`、`Create`（admin/recruiter）、`Update`（仅传变化字段，支持仅 active 切换；无变化不发事件）、事件发布（失败中止用例）、`ListActiveForTenant`（显式租户的内部读，仅活跃、稳定排序，供 Agent 上下文）。
  - 存储：内存与 PostgreSQL 双适配器；**迁移 0023** `hiring_memory` 表（RLS + `tenant_id` 策略 + `ios_app` 读写授权、两个查询索引、软停用）；乐观锁（`version` + base version；陈旧写入返回 `ErrVersionConflict` → 409）。
  - HTTP：`GET/POST /api/hiring-memory`、`GET/PATCH /api/hiring-memory/{id}`。角色矩阵与 Node 一致：admin/recruiter 读写、auditor 只读、interviewer/observer 403；机器凭据无 scope（fail-closed，`scope.go` 未列即拒）；跨租户 404 不泄露存在性。
  - 审计：事件经 outbox 进入审计链，`entityIDOf` 增加 `memory_id`，元数据白名单增加 `kind/title/active`；正文不进入审计 payload。
- **Agent 上下文注入（领域间编排）**：Agent 定义 `MemoryProvider` 端口（`ActiveMemory`）与 `WithMemory`；ExecuteRun 在调用模型前读取租户活跃记忆（最多 20 条），以 "Tenant hiring memory (human-curated context...)" 段落注入 user 消息；系统消息的"不做录用决定、不编造"约束保持不变；**记忆读取失败则中止，不调用模型**（不在缺少租户约束的情况下产出草稿）；无 provider/空记忆时不出现空段落。组合根以 `agentMemory` 适配器连接 Memory→Agent，Agent 不 import Memory。内存、PG、PG durable 三个组合根均已接线；`System` 增加 `Memory` 字段。
- **测试**：领域（校验边界含 160 rune 中文标题、trim、生命周期、仅 active 更新、无变化不发事件、空标题拒绝、Rehydrate 版本/无事件）；应用（角色矩阵、租户隔离 404、未知 kind 400、停用后仍可列出但不在活跃上下文、事件与 actor、发布失败中止）；适配器 PG（迁移 0023 真实库：CRUD 往返、跨租户不可见、乐观锁冲突、停用不入活跃上下文、管理列表仍可见）；HTTP（创建/未知 kind 400/角色矩阵/auditor 只读/停用/404/机器 403；跨租户 404 与空列表）；Agent（提示词包含活跃记忆、系统约束保留、无 provider 无段落、空记忆无空段、读取失败不调模型且 run 保持 running）；集成（内存系统：创建+停用进入审计链、actor 与 entity 正确、跨租户不可见；Agent 经真实组合根执行时提示词含活跃记忆且不含已停用记忆）；冒烟（`/api/hiring-memory` 列表 200、创建 201，UTF-8 中文标题/正文往返正确）。
- 架构测试把 `internal/memory/domain` 纳入"领域纯净"检查。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Go 后端没有 Hiring Memory 上下文（产品与文档宣称、Node 有，Go 缺失） | 新增第十个上下文：领域/应用/内存+PG 适配器/迁移/HTTP/审计 |
| 2 | Agent 提示词只有 kind + inputRef，AI 草稿缺少租户标准与证据规则 | `MemoryProvider` 端口 + 活跃记忆注入提示词 |
| 3 | 记忆读取失败可能静默降级为"无记忆"运行 | 读取失败即中止，不调用模型；run 保持 running |
| 4 | 记忆可能被跨租户读取或未授权角色/机器读取 | RLS + service 租户谓词 + 角色矩阵 + 机器 fail-closed + 跨租户 404 |
| 5 | 并发编辑互相覆盖 | 乐观锁 version，陈旧写入 409 |
| 6 | 无变化更新也会产生审计噪声 | 聚合层检测无变化不发事件 |

### 本轮验证

- 默认构建：**27** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **222** 个、测试函数 **307** 个。
- `-tags pgtest -p 1`：**34** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增迁移 0023。
- Node 旧系统回归：**38/38** 通过。
- 进程冒烟（内存模式）：`/api/hiring-memory` 200、创建 201，中文标题正文往返正确。
- 全量 PG 后权限复核：`plans` 写权限 false、`audit_logs` UPDATE/DELETE false（既有不变式保持）。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 20/20 | 新上下文独立；Agent 仅依赖端口，不 import Memory |
| 不变式与状态机 | 19/20 | 软停用、乐观锁、校验边界；无删除语义（有意保留历史） |
| 租户与安全 | 20/20 | RLS + 谓词 + 角色矩阵 + 机器 fail-closed + 跨租户 404 |
| 事件与一致性 | 20/20 | 创建/更新事件进 outbox→审计链，发布失败中止；无变化无事件 |
| 错误与契约 | 19/20 | 400/403/404/409 语义稳定；与 Node 在未知 kind 上刻意更严格 |
| 可测试性 | 20/20 | 领域/应用/PG/HTTP/Agent/集成/冒烟七层覆盖 |
| 工程/可维护性 | 20/20 | 内存与 PG 行为一致；迁移/文档/README 同步；纳入架构测试 |
| **总分** | **98/100** | "有灵魂"的产品核心能力首次在 Go 后端可执行 |

## 4.29 阶段 3 第二十六轮：公开职位站与公开投递（隐私同意门禁 + 窄租户解析 + 原子 UnitOfWork）

### 本轮完成

- **缺口定位**：Node 产品有完整的企业招聘主页 `GET /api/public/careers`、`GET /api/public/careers/{tenant}/jobs/{job}`、`POST .../apply`（隐私同意门禁、重复投递 409、候选人按邮箱复用、`applicant_consents` 记录、`careers_page` 来源），README 也把"招聘主页"列为自建能力；但 Go 后端的 jobs 只能通过登录后的租户 API 看到，**没有任何公开投递入口** —— "开放招聘"这条产品主链路在 Go 里是断的。这轮补齐。
- **窄租户解析（不开口子）**：公开页面在租户会话存在之前就要解析租户。沿用 0004 的"交易局部设置 + 窄 SELECT 策略"设计，**迁移 0024** 增加 `tenant_public_careers` 策略：只有 `app.public_tenant_slug` 等于租户 id 或 slug 的那一行可见，其他租户行仍被 RLS 遮蔽；不新增 BYPASSRLS 角色、不新增跨租户查询路径。`tenant.Repository.PublicFind`（内存 + PostgreSQL）是唯一入口；未知租户 404；suspended/closed 租户也返回 404（不泄露状态）；未配置解析器时显式 503 而不是猜租户。
- **公开面只暴露在招职位**：`JobRepository.ListPublic` 在 SQL 中过滤 `status='recruiting'`，`PublicJob` 对非 recruiting 职位 404；draft / pending / approved-未发布 / paused / closed 全部不可见。公开视图只含 tenant(id/slug/name) 与 job(title/dept/location/headcount/jd/requirements)，不含薪资内部字段、rubric、created_by 等。
- **同意门禁**：没有 `consent:"granted"` 的投递返回 400 与稳定错误码 `CONSENT_REQUIRED_PUBLIC`（对齐 Node）；同意版本（`v1`）与隐私声明一起返回；**迁移 0024 的 `applicant_consents`** 记录 application/candidate/version/ip/user_agent，**只追加**（重复同意同一 application+version 被唯一约束拒绝）；未配置同意存储时拒绝投递（503），不会"先收申请再补同意"。
- **公开投递语义**：候选人在租户内按邮箱复用（大小写不敏感）；同一候选人对同一职位重复投递返回 409 `APPLICATION_EXISTS`；来源固定 `careers_page`；邮件格式校验；简历长度上限（20000 字符）。公开投递**不再写 `recruiting.application_submitted`**，而是单个 `recruiting.application_public_submitted`，事件与审计的 actor 为 `candidate`（candidate id），payload 含 `consent_text_version`，无 PII。
- **审计归属与实体修正**：为支持公开事件的 `entity_type=recruiting`、`entity_id=<application_id>`，修掉了审计消费者长期存在的映射缺陷 —— 原来按固定 key 顺序取 id，`application_id` 排在 `job_id` 之后，导致所有投递事件在审计链里都被记成 job 实体。现在 `entityIDOf(event, payload)` 按事件名的聚合前缀取主键（application/job/offer/session/evaluation/run/api_key/membership/user/subscription/invoice/intent/refund/memory/rubric），有回退，并为新事件补了 `application_public_submitted`。
- **原子性**：公开投递要写候选人、投递、同意、outbox 四类记录。`Server.WithPublicTenantResolver(sys.ResolvePublicTenantID)` + 既有 UnitOfWork：durable 模式下先解析租户，再在**该租户的事务**里执行 `ApplyPublicJob`，四类写入与 outbox 同提交同回滚；内存模式无事务。
- **跨域端口**：Recruiting 定义 `PublicCareersTenantResolver` 端口，由组合根用 tenant 仓储的 `PublicFind` 适配（Recruiting 不 import tenant 仓储）；`System` 增加 `Memory`（上一轮）与 `resolvePublicTenant` 字段；内存/PG/PG durable 三种组合根都接线。
- **测试**：领域（公开投递校验、单事件与 candidate actor、同意记录校验与长度截断）；PG durable HTTP（匿名公开投递经真实租户解析进入 UnitOfWork，outbox 与同意行同事务立即可见、重复 409、未知租户 404）；应用（只列在招职位、暂停后消失、公开按 id 取详情；无同意 400 专用码、无效邮箱 400、重复 409、事件 candidate+consent 版本；suspended/未知/空白租户 404、未配置 503、解析器故障不泄露；paused 职位 409）；HTTP（平台建租户→发布职位→匿名 careers 索引/详情；draft 404；无同意 400 `CONSENT_REQUIRED_PUBLIC`；投递 201；重复 409 `APPLICATION_EXISTS`；审计里事件 actor=candidate 且 entity_id=application；未知租户 404）；PG（0024 策略只暴露目标租户、按 id/slug 解析、未知 404、索引/候选/投递/同意跨租户不可见、`ListPublic` 只出 recruiting、重复同意被拒、同意行跨租户不可见）；内存组合根端到端；真实进程冒烟（匿名未知租户 404、平台建租户后匿名 careers 200）。
- 修正测试中 SQL 清理顺序（consent→application→candidate→job）以支持重复运行。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Go 后端没有公开职位站与公开投递，产品主链路断裂 | 三个公开路由 + 领域/应用/存储/HTTP 全链路 |
| 2 | 公开读必须解析租户但不能扩大跨租户读取 | 0004 式窄策略 `tenant_public_careers` + `PublicFind`；不新增 bypass 角色 |
| 3 | 草稿/暂停/关闭职位可能被公开 | SQL 过滤 recruiting + 应用层 404/409 双层 |
| 4 | 公开投递没有隐私同意门禁 | `consent` 必填 + 400 专用码 + 追加式 `applicant_consents` |
| 5 | **审计把投递事件记成 job 实体**（`entityIDOf` 固定 key 顺序） | 按事件名映射主键；补 rubric/公开投递映射 |
| 6 | 公开投递跨四类写入不原子（durable 模式） | 解析租户后在该租户 UnitOfWork 中执行 |
| 7 | 公开事件若带登录 cookie 可能被误归属用户 | 公开路由不读 cookie；事件 actor 固定为 candidate |
| 8 | 重复投递可能产生重复人/重复申请 | 邮箱复用 + 事前查重 + 唯一约束兜底 → 409 |

### 本轮验证

- 默认构建：**27** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **232** 个、测试函数 **318** 个。
- `-tags pgtest -p 1`：**34** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增迁移 0024。
- 真实进程冒烟（内存模式）：匿名 `GET /api/public/careers/no-such-tenant` → 404；平台登录并创建租户后匿名 `GET /api/public/careers/smoke-co` → 200，返回 tenant 与空 jobs（无内部字段）。
- 全量 PG 后权限复核：`plans` 写权限 false、`audit_logs` UPDATE/DELETE false。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 公开投递走聚合；同意记录独立；跨域仅端口 |
| 不变式与状态机 | 19/20 | 公开只出 recruiting；同意只追加；重复投递 409 |
| 租户与安全 | 20/20 | 窄公开策略；不新增 bypass；不泄露租户存在性与状态 |
| 事件与一致性 | 19/20 | 单事件 candidate actor；durable 模式原子四写；无 PII |
| 错误与契约 | 19/20 | CONSENT_REQUIRED_PUBLIC / APPLICATION_EXISTS 对齐 Node；404/409/503 稳定 |
| 可测试性 | 20/20 | 领域/应用/HTTP/PG/组合根/冒烟六层；重复运行幂等 |
| 工程/可维护性 | 19/20 | 事件主键映射修复有回退；迁移与 README 同步 |
| **总分** | **98/100** | 招聘闭环的第一个公开入口可用，且没有为便利性扩大租户读取面 |

## 4.30 阶段 3 第二十七轮：候选人同意链接（公开令牌 + 候选人为 actor 的同意决定 + 窄令牌查找）

### 本轮完成

- **缺口定位**：Node 产品中同意是**候选人自己的行为** —— 会话创建即生成候选人同意链接，候选人在浏览器打开 `/consent/{token}` 完成同意/拒绝/撤回（`POST /api/public/consent/{token}`，actor 为 candidate）。Go 后端此前只有招录官代录同意的 `POST /api/interviews/{id}/consent`，没有"候选人亲自同意"的路径 —— 在"同意必须是本人、可选范围、可撤回"这一核心合规要求上，Go 实际只有一半。
- **令牌模型（迁移 0025）**：`interview_sessions` 增加 `consent_token_hash` 与 `consent_token_expires_at`；**只有 SHA-256 哈希入库**，原始令牌仅在签发时返回一次。令牌随机 24 字节（十六进制 + `ios_cns_` 前缀）。`consent_link_lookup` 策略：当 `app.consent_token_hash` 匹配且**当前没有租户事务**（`app.tenant_id` 为空）时，仅该会话行可见 —— 不新增 BYPASSRLS、不改变既有租户策略。
- **领域**：`Session.SetConsentLink(hash, expiresAt, now)`（空哈希/过去时间校验；已完成或取消的会话拒绝重新签发；替换旧令牌；产生 `interview.consent_link_rotated` 事件），`ConsentTokenHash`/`ConsentTokenExpiresAt` 读方法，`Rehydrate` 输入增加令牌字段（不产生事件）。
- **应用**：`IssueConsentLink`（管理员/招聘官/该场面试官可签发；观察员/审计员/其他面试官 403；旧链接立即失效）、`ResolveConsentToken`（未认证路径，按哈希解析出 tenant/session；未知/空令牌 404）、`PublicConsent`（候选人视图，过期 410 `CONSENT_EXPIRED`）、`ApplyPublicConsent`（grant/refuse/withdraw；记录租户与文本版本；重复同意 409 `CONSENT_ALREADY_GRANTED`；recording 必需；grant 后状态 consented；withdraw 触发既有事件级联清理）、`ResolveConsentLinkWithTenant`（供 HTTP 打开租户事务）。同意决定以合成的 candidate principal 发布，审计 actor 为 `candidate` 而非招聘官。
- **HTTP**：`POST /api/interviews/{id}/consent-link`（认证；返回 `token`、`expires_at`，配置了 `PUBLIC_BASE_URL` 时附 `candidate_link`）；`GET/POST /api/public/consent/{token}`（匿名；不读 cookie；grant 传入 scopes、refuse/withdraw 无需 scopes）。公开 POST 先解析令牌到租户，再（durable 模式）在**该租户的 UnitOfWork** 内执行决定，会话写入 + outbox 同事务；令牌解析本身在事务外完成（策略只在无租户事务时生效）。
- **错误语义对齐**：`CONSENT_EXPIRED` 410、`CONSENT_ALREADY_GRANTED` 409、未知令牌 404、未知 decision/缺 recording 400 —— 与 Node 行为一致。候选人的公开同意路径不改变"招录官代录同意"的既有内部用例（保留给兼容与内部工具）。
- **实现细节修正**：令牌解析 policy 条件 `current_setting('app.tenant_id', true) = ''` 在设置为 NULL 时不为真，改为 `COALESCE(..., '') = ''`，否则租户事务外解析永远失败；`entityIDOf` 对 `consent_*` 事件补 `session_id` 主键映射（新增 `interview.consent_link_rotated` 也归到 session）。
- **测试**：应用（签发/轮换/旧令牌失效/跨租户与角色拒绝；公开视图；grant 校验与状态变化、重复同意 409；refuse→manual；withdraw 冲突与成功后状态；过期 410、未知/空白 404 —— 4 个测试）；HTTP（管理员签发→匿名视图→缺 recording 400→grant 200→重复 409→withdraw 200；观察员签发 403；未知令牌 404；审计 actor 为 candidate 的 grant 与 withdraw）；PG（真实库：令牌解析到租户/会话、候选人同意写入后新读取可见、仅存哈希不存原令牌、旧令牌轮换后失效、审计 candidate actor 与 entity、跨租户 token 被拒）；冒烟（真实进程签发链接 + 匿名 GET 视图 200）。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Go 缺少候选人亲自同意的路径（只有招录官代录） | 令牌签发 + 匿名公开视图/决定 + 单位事务写入 |
| 2 | 同意链接令牌若明文入库，泄露即等于可代同意 | 只存 SHA-256 哈希；原始令牌仅签发时返回一次 |
| 3 | 公开解析令牌需要跨会话读取但不能扩大读面 | 0025 窄策略：按令牌哈希、仅无租户事务时可见、只读 |
| 4 | 同意决定可能被误归属招录官 | 决定以合成 candidate principal 发布事件，审计 actor=candidate |
| 5 | 重复同意、过期、空 scope、缺 recording 的错误语义 | 409/410/400 与稳定错误码，与 Node 一致 |
| 6 | 旧链接轮换后仍可用 | `SetConsentLink` 每次替换哈希；旧令牌立即 404 |
| 7 | **`current_setting(..., true) = ''` 在 NULL 时不成立** | 改为 `COALESCE(..., '') = ''` |
| 8 | 新事件 `consent_link_rotated` 的审计主键映射 | `consent_*` 统一映射到 `session_id` |

### 本轮验证

- 默认构建：**27** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **237** 个、测试函数 **324** 个。
- `-tags pgtest -p 1`：**34** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增迁移 0025。
- Node 旧系统回归：**38/38** 通过。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 令牌与同意决定由会话聚合承载；公开路径走领域方法 |
| 不变式与状态机 | 20/20 | 令牌哈希/过期、旧链接失效、重复同意 409、withdraw 级联 |
| 租户与安全 | 20/20 | 窄查找策略、无租户事务限制、无 bypass 角色、不泄露存在性 |
| 事件与一致性 | 19/20 | candidate actor；durable 模式租户事务内写入+outbox |
| 错误与契约 | 19/20 | 400/404/409/410 与 Node 对齐；空 scope/缺 recording 稳定 |
| 可测试性 | 20/20 | 应用/HTTP/PG/冒烟；过期与轮换路径均覆盖 |
| 工程/可维护性 | 19/20 | 迁移、README、审计映射同步；与既有代录路径兼容 |
| **总分** | **98/100** | 同意从"招录官代录"补齐为"候选人本人且可撤回" |

## 4.31 阶段 3 第二十八轮：通知本地发件箱（Notifications 上下文）与面试邀请跨上下文编排

### 本轮完成

- **缺口定位**：Node 产品有"申请 → 生成面试会话 + 候选人同意链接 → 写入本地通知发件箱（`interview_consent_link`）→ 人工标记已发送"的跨上下文邀请链路，且通知有独立的读写角色边界（admin/recruiter/auditor 可读，admin/recruiter 可写，interviewer 403）。Go 此前二者都没有：`integration/hiring.go` 里甚至留着 `onApplicationStageChanged` 的占位注释"Real reactions (notification, ...) "，通知上下文完全缺失。第十一个 DDD 上下文与首个跨上下文邀请用例因此落地。
- **通知领域（`internal/notifications/domain`）**：`Notification` 聚合 —— 本地发件箱消息（channel 固定 `local_outbox`、template、to_email、subject、body、link、ref_type/ref_id、created_by、status queued/sent、created_at、sent_at）。`NewNotification` 校验租户、模板/主题/正文/链接/引用长度（60/200/4000/500/64 rune，与 Node 上限对齐）、收件人邮箱格式与长度（空收件人允许，用于内部通知），`"sent"` 只能由 `MarkSent` 置位且幂等（重复标记不产生第二个事件）。事件 `notification.queued` / `notification.sent`。**不伪造投递**：`sent` 是人工断言，服务本身从不断言已送达。
- **存储（迁移 0026）**：`notifications` 表（RLS + FORCE、`status CHECK IN ('queued','sent')`、`version`、租户创建时间索引、`(tenant_id, ref_type, ref_id)` 索引、grant 给 `ios_app`）；内存与 PostgreSQL 适配器（乐观锁 `version`，陈旧保存返回 `ErrVersionConflict`；跨租户不可见）；`List` 按 created_at DESC、id DESC。
- **应用（`internal/notifications/application`）**：`Queue`（admin/recruiter；发布事件，失败中止）、`List`/`Get`（admin/recruiter/auditor 可读）、`MarkSent`（admin/recruiter；幂等）、`QueueInterviewInvite`（唯一的邀请消息文案装配点：主题 `面试邀请：<岗位>`、正文含候选人同意链接、引用 session）。API Key（machine）在服务层 fail-closed（读与写都拒绝），即使 scope 表给了权限。
- **HTTP**：`GET/POST /api/notifications`、`GET /api/notifications/{id}`、`POST /api/notifications/{id}/sent`、`POST /api/applications/{id}/interview-invite`。邀请返回 `201 {session_id, candidate_link, notification}`（与 Node 对齐）。
- **跨上下文编排（`internal/integration/interview_invite.go`）**：`System.InviteApplication(ctx, applicationID, baseURL)` —— Recruiting 窄读（`InterviewInviteContext`：application + job 标题/rubric + candidate 姓名/邮箱，经 `CandidateRepository.FindByID` 新增的窄读端口）→ Interview `CreateSession` + `IssueConsentLink` → Notifications `QueueInterviewInvite`。先校验 `PUBLIC_BASE_URL`（缺失 503，绝不返回相对链接）、job 必须绑定 rubric（缺失 400 `RUBRIC_REQUIRED`，与 Node 的 `RUBRIC_REQUIRED` 对齐）、actor 必须为 admin/recruiter 且非 machine。**原子性**：HTTP 路由经 `withAuth` 的每请求 UnitOfWork，会话、令牌哈希、通知与三条 outbox 事件（`interview.session_created`、`interview.consent_link_rotated`、`notification.queued`）在同一租户事务提交或回滚（真实 PG 已断言）。
- **审计**：`primaryEntityKey` 增加 `notification.*` → `notification_id`；元数据白名单只取 `template/ref_type/ref_id`，**不复制 body/to_email/link**（正文含候选人同意令牌，邮箱为 PII）。
- **架构测试**：`archtest.domainDirs` 新增 `internal/notifications/domain`，保证新上下文的领域包同样无基础设施导入。
- **测试**：领域 2（默认值/校验/幂等/事件）；应用 4（队列-列表-标记、单事件幂等、角色与 machine 拒绝、邀请文案）；HTTP 1（邀请 201 且链接可解析、列表/单读/标记已发送、审计 actor 与 entity 且元数据无正文、interviewer 403、observer 邀请 403、未知申请 404、无 PUBLIC_BASE_URL 503、无 rubric 400）；集成 2（三上下文组合 + 公开同意可解析；无 baseURL/未知申请/跨租户/observer/无 rubric 全部失败且不留下会话或通知）；PG 2（RLS 与生命周期、逐行 SQL 计数验证 RLS）；真实 PG durable HTTP+UoW 1（会话/令牌/通知/三条 outbox 同事务，匿名同意视图可解析，标记已发送）。冒烟已验证邀请→发件箱→标记已发送的全链路。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Go 缺少通知上下文（占位注释指向它） | 第十一个上下文：领域/应用/内存+PG/HTTP，迁移 0026 |
| 2 | 缺少"申请 → 面试邀请 → 同意链接 → 通知"跨上下文链路 | `System.InviteApplication`：三上下文编排，邮件/链接只落通知与响应 |
| 3 | 邀请若在无 `PUBLIC_BASE_URL` 时生成相对同意链接 | 503 `PUBLIC_BASE_URL_NOT_CONFIGURED`，不创建会话 |
| 4 | 职位未绑定 rubric 时可能建出无法评分的会话 | 400 `RUBRIC_REQUIRED`，与 Node 对齐，先于会话创建 |
| 5 | 通知正文含候选人同意令牌，不能进审计 | 元数据白名单仅 `template/ref_type/ref_id`；测试断言无 body |
| 6 | API Key 可能被 scope 表放行写通知 | 应用层 machine fail-closed；路由不在 machine scope 表内（默认拒绝） |
| 7 | 通知保存无乐观锁语义 | 内存/PG 均以 `version` 冲突返回 `ErrVersionConflict`，应用映射 409 |
| 8 | 审计把 `notification.queued/sent` 记成空实体 | `primaryEntityKey` 增加 context 前缀映射；`notification_id` 加入回退键 |

### 本轮验证

- 默认构建：**29** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **250** 个、测试函数 **336** 个。
- `-tags pgtest -p 1`：**36** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增迁移 0026。
- Node 旧系统回归：**38/38** 通过。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 19/20 | 发件箱为独立上下文；邀请编排在组合根而非某个上下文内部 |
| 不变式与状态机 | 20/20 | 长度/格式上限与 Node 对齐；`sent` 只能由人工置位且幂等 |
| 租户与安全 | 20/20 | RLS + 乐观锁；machine 与 observer 在服务层拒绝；令牌不入审计 |
| 事件与一致性 | 19/20 | 邀请在同一租户 UoW 提交；无 provider 时不伪造投递 |
| 错误与契约 | 19/20 | 201 响应形状与 Node 对齐；503/400/403/404 稳定错误码 |
| 可测试性 | 20/20 | 领域/应用/HTTP/集成/PG/真实 durable UoW/冒烟 |
| 工程/可维护性 | 18/20 | archtest 纳入新上下文；迁移与 README 同步；消息文案单点化 |
| **总分** | **95/100** | 通知为本地发件箱（真实投递、重试、模板库仍待后续轮次） |

## 4.32 阶段 3 第二十九轮：自建支付记录、部分退款与只追加账本

### 本轮完成

- **缺口定位**：Node 产品的自建支付面是"付款意图 → 确认后写入 `payments` 行、发票置 paid、写一条 credit 的 `ledger_entries` → 管理员可对某笔 payment 部分/全额退款、写 debit 账本 → `GET /api/payments` 返回 intents/payments/refunds/ledger 四条读模型"。Go 此前只有 payment_intents 与发票 MarkPaid：**没有 payment 行，退款无处可依，账本完全缺失**；`billing/domain` 里的 `Refund`/`LedgerEntry` 类型定义了却从未被任何用例或适配器使用。
- **领域**：`Payment`（不可变付款证据，构造校验租户/发票/意图/金额/参考号与长度，状态仅 `succeeded`）、`Refund` 增加 `createdBy` 与 `NewRefundBy`（`NewRefund` 保留兼容）、`RehydrateRefund`、`LedgerEntry` 增加 `NewLedgerEntry`（类型与方向白名单、金额必须为正）；新增领域错误 `ErrPaymentExists`（同一意图重复付款）、`ErrRefundExceedsPaid`。
- **迁移 0027**：`payments`（`UNIQUE(intent_id)` 防重复确认、amount>0 CHECK）、`refunds`、`ledger_entries`（entry_type/direction CHECK、metadata JSONB）；三表均 RLS+FORCE；**`ios_app` 仅 SELECT+INSERT**（无 UPDATE/DELETE），使账本与退款在权限层面即不可篡改。
- **应用**：`ConfirmPayment` 在原有意图确认 + 发票 MarkPaid 之后写 payment 行与 credit 账本条目（同一租户事务；唯一索引兜底重复确认）；`RefundPayment`（仅管理员；金额>0、不超过剩余可退、原因截断 500 rune；写 refund + debit 账本；新错误码 `REFUND_EXCEEDS_PAID` 400）、`ListPaymentsLedger`（admin/recruiter 可读，oauth machine/observer/interviewer/auditor 拒绝）、`GetPayment`、`PaymentForIntent`（未确认前 404）；内存实现与持久化实现同一路径。事件 `billing.refund_created` 与既有 payment/invoice 事件一起进入审计链。
- **并发安全**：`SaveRefund` 用**事务级 advisory lock**（`pg_advisory_xact_lock(hashtextextended(tenant:payment,0))`）串行化同一 payment 的退款，再重新核对剩余可退金额。初版用 `SELECT ... FOR UPDATE` 锁 payment 行，但 0027 刻意不给 `ios_app` 对 payments 的 UPDATE 权限，行锁因此被权限拒绝 —— 改用 advisory lock 后既保证"两笔并发部分退款不可超退"，又保持 payments 的只插入语义。
- **HTTP**：`GET /api/payments`（四条读模型）、`GET /api/payments/{id}`、`GET /api/payments/intents/{intent}`、`POST /api/payments/{id}/refund`；全部走 `withAuth` 的请求级 UnitOfWork，因此"付款确认 → payment+账本+发票"与"退款 → refund+账本"各自同事务提交或回滚。无任何 machine scope 可达这些路由（默认拒绝）。
- **失败回滚**：内存模式下 refund 写入后若事件发布失败，显式回滚内存 refund/账本写入（durable 模式由调用方事务回滚保证），避免"事件失败但仍留下退款"。
- **测试**：领域 3（Payment 校验矩阵、Refund 剩余额度/长度/事件/Rehydrate、Ledger 白名单）；应用 3（内存全链路：确认→payment+credit→部分退款→剩余退款→超退 400→账本计数；事件 actor；发布失败回滚与幂等）；HTTP 1（确认后 404→200、账本四条、部分退款两笔、超退 400、recruiter 退款 403、observer/auditor/machine 读取 403）；PG 1（唯一索引防重复、advisory-lock 下剩余额度、跨租户不可读不可退、**raw SQL 验证 UPDATE/DELETE 被权限拒绝（6 条语句）**）；真实 PG durable HTTP+UoW 1（确认在单事务写完 payment/ledger/发票、重复确认 409、HTTP 部分退款写 refund+debit、超退 400 且不留行、outbox drain 后审计 actor=user）。
- 既有测试修复：PG 计费测试的 cleanup 改为用 migrator 角色清理 `ledger_entries/refunds/payments`（`ios_app` 已无 DELETE 权限，这是本轮不变式的直接体现）；`TestBillingEventsReachAuditChain` 增补退款事件断言。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | Go 只有 payment_intent，没有 payment 记录，退款无对象 | 0027 payments 表 + `Payment` 聚合 + 确认时同事务写入 |
| 2 | 退款与账本完全缺失（Node 已有 `/api/payments` + `/refund`） | `RefundPayment` + append-only 账本 + 四条读模型 HTTP |
| 3 | 同一意图重复确认可能写出两笔 payment | `UNIQUE(intent_id)` + 应用层 `ErrPaymentExists` → 409 |
| 4 | 多笔部分退款可能超退 | 领域按剩余可退金额校验；PG 用事务级 advisory lock 串行化并二次核对 |
| 5 | 账本/退款可被应用角色改写 | 表 RLS + ios_app 仅 SELECT/INSERT（无 UPDATE/DELETE），PG 测试用原始 SQL 验证 6 条越权语句全部被拒 |
| 6 | 行锁需 UPDATE 权限，与 append-only 冲突 | 改用 `pg_advisory_xact_lock`，不再碰 payments 的 UPDATE 权限 |
| 7 | 内存退款在事件发布失败后残留 | 显式回滚 refund/账本写入 |
| 8 | 权限收紧后旧 PG 计费测试 cleanup 失败 | cleanup 改用 migrator 角色清理；测试变更本身证明权限生效 |

### 本轮验证

- 默认构建：**29** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **258** 个、测试函数 **345** 个。
- `-tags pgtest -p 1`：**36** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。新增迁移 0027。
- Node 旧系统回归：**38/38** 通过。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 20/20 | Payment/Refund/Ledger 在 Billing 上下文内，金额全程整数分 |
| 不变式与状态机 | 20/20 | 唯一意图付款、剩余可退上限、账本类型/方向白名单、无浮点 |
| 租户与安全 | 20/20 | RLS+FORCE；账本/退款/付款对应用角色仅 SELECT/INSERT；machine 全拒 |
| 事件与一致性 | 19/20 | 确认与退款各自单事务写入；outbox 审计；内存发布失败回滚 |
| 错误与契约 | 19/20 | 400/403/404/409 及 `REFUND_EXCEEDS_PAID` 稳定码；响应形状对齐 Node |
| 可测试性 | 20/20 | 领域/应用/HTTP/PG 权限/真实 durable UoW/冒烟 |
| 工程/可维护性 | 18/20 | 迁移与 README 同步；清理脚本随权限模型调整 |
| **总分** | **96/100** | 自建支付闭环补齐；真实支付网关/对账/发票 PDF 仍不在本轮 |

## 4.33 阶段 3 第三十轮：审计 CSV 导出（`/api/audit/export`）与审计导出的自身审计

### 本轮完成

- **缺口定位**：Node 产品的 `GET /api/audit/export` 是租户审计员/管理员导出本租户审计链为 CSV 的能力（带 BOM、`action` 前缀过滤、元数据 JSON 列、文件名 `interviewos-audit-<日期>.csv`），且**导出行为本身会写一条 `audit.exported`**。Go 后端此前只有 `GET /api/audit` JSON 列表，没有导出能力 —— 审计链可读不可带出，面向审计/合规交付的核心出口缺失。
- **应用用例**（`audit/application/export.go`）：`ExportAudit(ctx, actionFilter)` —— 仅 `admin`/`auditor`（与 `List` 同一门禁），machine/API Key 显式拒绝（该路由不在 machine scope 表内，默认拒绝 + 服务层 fail-closed）；先经 `List` 校验哈希链完整性，再按与 Node 相同的列序输出 `time,action,actor_type,actor_id,entity_type,entity_id,tenant_id,metadata`；UTF-8 BOM + CRLF、标准 CSV 引号转义（`encoding/csv`，嵌入引号双写）；元数据列序列化为 JSON；`action` 参数按前缀过滤（与 Node 的 `LIKE '<prefix>%'` 一致）；导出上限 500 行。
- **顺序与链语义**：`List` 返回的是**插入顺序（最旧在前）的窗口**，因为 `VerifyChain` 按插入顺序校验 `PrevHash`；`ExportAudit` 在校验后按**最新在前**输出（与 `GET /api/audit` 的 JSON 视图和 Node 导出一致）。导出快照在写 `audit.exported` 之前读取，因此导出文件本身不包含描述它自己的那一行 —— 文件是忠实快照。
- **HTTP**（`transport/httpapi/audit_export.go`）：`GET /api/audit/export`（`withAuth`，不是平台路由）；响应 `Content-Type: text/csv; charset=utf-8`、`Content-Disposition: attachment; filename="interviewos-audit-YYYY-MM-DD.csv"`；导出经请求级 UnitOfWork 时 `audit.exported` 与导出同事务提交或回滚。
- **测试**：应用 2（CSV 结构：BOM/表头/最新在前/转义元数据 → 与 Node 一致；前缀过滤；导出自身写入 `audit.exported` 及 actor/entity/metadata；recruiter/interviewer/observer/匿名/machine 全拒；跨租户导出只含本租户行）；HTTP 1（admin 导出 200 + 附件头 + BOM + 表头 + 事件行；`audit.exported` 入链；auditor 可按前缀过滤；recruiter 403、machine 403、匿名 401）；真实进程冒烟（导出 200、`text/csv; charset=utf-8`、含 BOM 与事件行）。
- **顺手加固**：`ExportAudit` 的 machine 拒绝补在 `List`（auditor 角色可被 machine 持有）之前，避免构造 machine+auditor 主体绕过；导出走 `List` 的链校验，链被破坏时导出直接失败而不是导出一份"看起来正常"的文件。

### 本轮发现并修复的缺陷

| # | 缺陷 | 修复 |
|---|---|---|
| 1 | 审计链无导出出口（Node 有 `/api/audit/export`） | CSV 导出用例 + HTTP 路由，列序/BOM/文件名对齐 |
| 2 | 导出行为本身不可审计 | 导出后追加 `audit.exported`（entity=audit_log，metadata 含 filter 与行数） |
| 3 | `List` 的窗口顺序是插入序，直接导出会是旧在前 | 校验后倒序输出最新在前；校验仍作用于原始窗口 |
| 4 | machine 主体可持 auditor 角色调用导出 | 服务层显式拒绝 machine；路由默认不在 scope 表中 |
| 5 | CSV 注入/转义风险（元数据含逗号、引号、换行） | 用标准库 CSV 引号转义，JSON 元数据单元格双写引号 |

### 本轮验证

- 默认构建：**29** 个包全部通过；`go vet` 通过；`gofmt` 干净；Go 文件 **262** 个、测试函数 **348** 个。
- `-tags pgtest -p 1`：**36** 个包含测试的包全部通过（真实 PostgreSQL 16.9）。
- Node 旧系统回归：**38/38** 通过。
- 仍未执行 `go test -race`（环境无 gcc）。

### 本轮评分

| 维度 | 得分 | 说明 |
|---|---:|---|
| 领域边界与聚合 | 20/20 | 导出为审计上下文的应用读取用例，不触碰其他上下文 |
| 不变式与状态机 | 19/20 | 链校验先于导出；导出自身入链；快照不含自身 |
| 租户与安全 | 20/20 | admin/auditor 门禁；machine 双层拒绝；跨租户只含本租户行 |
| 事件与一致性 | 19/20 | `audit.exported` 经既有链（advisory lock）追加；UoW 下同事务 |
| 错误与契约 | 19/20 | 200/401/403 与附件头；列序与 Node 对齐；前缀过滤 |
| 可测试性 | 20/20 | 应用 2 + HTTP 1 + 真实进程冒烟 |
| 工程/可维护性 | 18/20 | 无新增迁移；文档与计数同步 |
| **总分** | **95/100** | 审计导出闭环补齐；平台级跨租户审计导出/PDF 仍不在本轮 |

## 5. 当前验证状态

- Go 包全部编译通过；`go vet` 通过；`gofmt` 干净；共 **262** 个 Go 文件、**348** 个测试函数，默认构建 29 个包全部通过；`-tags pgtest` 36 个包含测试的包全部通过（本机 PostgreSQL 16.9）。默认构建不依赖数据库。
- 测试覆盖：Interview 领域（状态机、同意、撤回、观察员、事件、乐观锁/Rehydrate）、Interview 应用（角色/租户隔离/事件）、Identity（用户/成员/API Key/MFA/会话、登录/认证/密钥生命周期、scrypt 哈希、平台管理员引导/平台会话、平台与租户会话互斥、服务端登出与吊销、machine 标记与 scope 目录、租户生命周期状态强制）、Tenant（slug/状态/地区/cell；平台控制面应用服务、PG 适配器、控制面审计）、Recruiting（Job/Application/Offer、跨租户、事件）、Evidence（AI 草稿/人工复核/提交/逐字校验）、Agent（审批/失败/步骤）、Audit（哈希链、只追加、租户隔离、窗口链校验、真实 PG 并发链、actor 归属（user / api_key / system））、Billing（金额/税/付款/退款/订阅/用量事件/配额；真实 PG 用量幂等、配额、发票、支付、订阅；平台用量/配额；配额变更审计）、Outbox（落库、投递、失败重试、保序、非法 payload、store 错误；真实 PG 待发、投递、标记、失败重试；metadata 持久化；**多 worker 租约认领与死信**）、集成流（跨上下文端到端、Offer 接受→hiring、撤回同意审计；真实 PG 仓储与持久化 outbox 的组合流程；平台控制面 PG 端到端；会话吊销 PG；PG outbox 审计归属；平台操作审计）、HTTP 传输（健康、登录、鉴权、职位创建、完整招聘端到端、跨租户、审计读取与角色拒绝；真实 PG + UoW 的原子提交与提交后响应；平台管理 API；API Key 管理 + scope 强制）。
- 已修正：Offer bonus 统一为整数月（`int`）；审计链排序改为 `seq`；认证查询改为窄 SELECT 策略；outbox UPDATE 策略与租户事务更新；请求事务失败不谎报成功；平台账户不能走租户登录；迁移并发加锁；登出做服务端吊销；机器主体强制 scope；审计事件归属贯穿 outbox；平台操作进入审计链；**outbox 多副本认领与死信**。
- 未执行：`go test -race`（本机 Go 1.19 + CGO 需要 gcc，环境无 C 编译器）；这些是环境限制，不是已通过项的替代。
- 已执行：`go test -tags pgtest ./...`（真实 PostgreSQL 16.9 本机实例：RLS、事务局部租户上下文、审计只追加、角色属性、适配器 CRUD、身份登录、计费、outbox、UoW）。
- 现有 Node 单体回归测试：38/38 通过（Go 独立模块，未改动旧实现）。
