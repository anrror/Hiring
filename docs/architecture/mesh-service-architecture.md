# InterviewOS 生产级目标架构：Cell-Based Mesh 多租户服务架构

> 本文定义**目标生产架构**。当前仓库保留本地单体 MVP 作为可运行参考原型；**目标实现语言为 Go，采用 DDD（领域驱动设计）分层**，单体不是目标形态，而是迁移起点。  
> 设计目标：在数万租户、数十万用户、高并发面试与 AI 任务下，做到**可水平扩展、故障隔离、租户隔离可证明、可审计、可搬迁、可灾难恢复**。

## 0. 结论先行

这不是“把现有模块拆成一堆微服务，再装一个 Istio”。

真正的生产架构是：

1. **Cell-based（单元化）**：每个 Cell 是独立的故障域和部署单元，包含自己的入口、服务、数据库分片、队列、对象存储、GPU 池与缓冲。一个 Cell 故障不会拖垮其他 Cell；一个租户再热也只能影响所在 Cell，必要时迁移到独立 Cell。
2. **Zero-trust Service Mesh**：服务间全部 mTLS，工作负载身份使用 SPIFFE；L4 用 ztunnel，L7 用 waypoint；默认拒绝；出口走 egress gateway 白名单。**Mesh 只解决“谁在调用谁”，不解决“能看哪个租户的数据”**。
3. **租户上下文是安全边界，不是请求头**：租户上下文来自经过验证的令牌与签名请求上下文，绝不信任客户端传入的 `X-Tenant-Id`。每一层都校验，缺失上下文必须失败关闭。
4. **数据隔离分层**：标准租户共享库表 + PostgreSQL RLS；进阶租户独立 schema/database；企业租户独立 Cell、独立集群、客户密钥。所有层都带 `tenant_id`，数据库角色不能拥有表、不能 `BYPASSRLS`。
5. **异步优先处理 AI 与媒体**：转写、证据抽取、Agent、导出等长流程通过事务 outbox → 事件总线 → Temporal 工作流执行，不占用同步请求线程。同步接口只处理用户可感知的短操作。
6. **每个服务拥有自己的数据**：不做跨服务共享数据库；跨域一致性靠领域事件与补偿工作流；服务间只通过 API 与事件交互。
7. **可运营性优先于“看起来先进”**：Kubernetes、托管数据库、托管 Kafka/对象存储、Istio ambient、Temporal、OpenTelemetry、GitOps 是推荐底座；不自研控制平面，不把每张表拆成一个服务。

推荐技术底座（具体产品可跟企业现状替换；**实现语言统一为 Go**）：

| 能力 | 推荐选择 | 关键原因 |
|---|---|---|
| 实现语言 | Go（1.22+），DDD 分层 | 静态编译、低内存、并发模型适合高并发服务与 Worker；单二进制部署；团队偏好 Go |
| 服务通信 | gRPC（内部）+ REST/JSON（外部、BFF） | 内部强类型契约与流式；外部兼容浏览器与集成方 |
| 容器底座 | 托管 Kubernetes | 多可用区、弹性、成熟运维 |
| Service Mesh | Istio ambient mode（ztunnel + waypoint） | sidecarless，L4 mTLS 开销低；需要 L7 授权的命名空间再上 waypoint |
| 数据库 | 托管 PostgreSQL，按 Cell/分片 | RLS、PITR、成熟事务能力；按租户拆分 |
| 数据访问 | `pgx` + 显式 SQL / sqlc 生成 | 控制租户上下文与 RLS，不隐藏 SQL；DDD Repository 端口包装 |
| 事件总线 | 托管 Kafka（sarama / franz-go） | 持久、可重放、按租户分区、适合高吞吐 |
| 工作流 | Temporal Go SDK | 长流程重试、超时、补偿、可观察 |
| 对象存储 | 托管对象存储 + KMS | 音频/导出件隔离、签名 URL、生命周期 |
| 身份 | 平台身份服务 + 每租户 OIDC/SAML/SCIM | 租户自带 IdP，工作负载独立身份 |
| 可观测 | OpenTelemetry Go SDK + Prometheus/Grafana + 日志平台 | 租户/Cell 维度定位 |
| 发布 | GitOps + 渐进式发布 + 租户灰度 | Cell 级爆炸半径控制 |

**Go + DDD 工程约定（详见 §16）：**

- 领域层不依赖 Gin/Chi、pgx、Kafka、Redis、LLM SDK；只放实体、值对象、领域服务、Repository 端口与领域事件。
- 应用层实现用例；依赖领域端口；只接收已认证的 `Principal` 与 `tenant.ID` 上下文。
- 适配层实现 PostgreSQL/Kafka/对象存储/模型供应商；Transport 层（net/http 或 gRPC）只做鉴权、解码、调用用例与错误映射。
- Go 没有类似 Java 的注解式事务边界；应用层使用显式 `UnitOfWork`/事务接口；每个事务必须先设置租户上下文，再访问仓储。
- 不使用全局 DB 连接或全局租户变量；不把 `tenant_id` 作为可选参数。租户上下文缺失必须失败关闭。

---

## 1. 设计前提与规模假设

### 1.1 业务约束

- 多租户 B2B 招聘 SaaS：企业管理员、招聘官、面试官、观察员、审计员、候选人。
- 敏感数据：候选人 PII、面试音频、转录、评分、AI 证据引文、Offer、薪酬。
- AI 任务：ASR、LLM 证据抽取、筛选、寻源、Copilot、评测；存在外部模型供应商与 GPU 推理。
- 合规要求：数据驻留、租户隔离、可审计、删除权、同意管理、客户密钥、DPA。
- 租户差异：标准客户追求密度；大客户要求独立数据库/Cell、BYOK、专属算力、定制数据保留期。

### 1.2 规模设计假设（需用压测校准）

以下不是硬承诺，而是架构设计基线：

| 维度 | 设计基线 |
|---|---|
| 租户数 | 10,000+ 标准租户；每个大区可独立扩容 |
| 用户数 | 每租户 10–10,000 用户；全局 100,000+ 活跃用户 |
| 同步 API | 单 Cell 峰值 1,000–2,000 RPS；全局按 Cell 线性扩展 |
| 并发面试 | 单 Cell 100+ 并发会话；音频/转录异步化 |
| ASR/LLM 任务 | 单 Cell 50–200 并发任务；队列化、可回放、有租户配额 |
| 租户峰值弹性 | 标准租户突增 10–50 倍；大客户独立 Cell/独立配额 |
| 延迟目标 | 常规读 p95 < 300ms；写 p95 < 800ms；转写按任务 SLA 另计 |
| 可用性目标 | 标准 99.9%；企业 99.95%（以报价/合同为准） |
| 恢复目标 | 标准 RPO ≤ 15 分钟、RTO ≤ 2 小时；企业 RPO ≤ 5 分钟、RTO ≤ 30 分钟（按 Cell/区域设计） |

### 1.3 非目标

- 不追求“几千个纳米服务”；不按每张表拆服务。
- 不把租户隔离只寄托在 Service Mesh 上。
- 不用全局共享数据库承载全部租户。
- 不在同步请求里执行长耗时 ASR/LLM/导出。
- 不把客户数据用于跨租户训练或共享的模型微调；除非合同明确授权并有技术隔离。

---

## 2. 架构总览

### 2.1 逻辑分层

```mermaid
flowchart TB
  subgraph GLOBAL["Global Control Plane（不承载租户业务数据）"]
    DNS["Global DNS / 路由边缘"] --> EDGE["Edge Router<br/>tenant → region/cell"]
    TP["Tenant Placement<br/>租户放置/搬迁/容量"]
    IAM["Identity Provider<br/>OIDC / SAML / SCIM / MFA"]
    CAT["Tenant Catalog<br/>租户/套餐/配额/特性"]
    BILL["Billing & Metering Aggregation"]
    ADM["Platform Admin Console"]
    REG["Model / Prompt Registry<br/>Feature Flags / Config"]
  end

  subgraph REGION["Region（数据驻留边界）"]
    subgraph CELL["Cell（独立故障域 / 部署单元）"]
      IGW["Ingress Gateway<br/>TLS / WAF / AuthN / 限流"]
      BFF["BFF / Public API"]
      MESH["Istio ambient<br/>ztunnel L4 mTLS + waypoint L7"]
      SVC["领域服务<br/>Recruiting / Interview / Evidence / AI / Platform"]
      ASYNC["事件与工作流<br/>Kafka + Temporal"]
      DATA["数据层<br/>PostgreSQL shards + Redis + 对象存储 + 搜索/向量 + 审计"]
      GPU["GPU / 模型推理池"]
      EGRESS["Egress Gateway<br/>AI / ATS / 通知白名单"]
      IGW --> BFF --> MESH --> SVC
      BFF --> ASYNC
      SVC --> DATA
      SVC --> ASYNC
      SVC --> GPU
      SVC --> EGRESS
    end
    subgraph CELL2["另一个 Cell（独立故障域）"]
      X["相同结构，独立数据库/队列/入口"]
    end
  end

  EDGE --> IGW
  TP --> CAT
  TP --> EDGE
  ADM --> TP
  ADM --> BILL
  REG --> SVC
  IAM <--> SVC
  ASYNC -. 异步事件 .-> DATA
  SVC -. 租户上下文 / 令牌校验 .-> IAM
```

### 2.2 Cell 的定义

一个 Cell 是一个**可独立部署、独立升降级、独立故障、独立恢复**的单元，至少包含：

- 一个入口网关（Ingress Gateway）及必要的 WAF/DDoS 防护。
- 一组领域服务 Pod（无状态，可按需水平扩展）。
- 一个独立的消息与工作流域（Kafka 主题、Temporal namespace/task queue，可按 Cell 隔离）。
- 一组独立的 PostgreSQL 分片（每分片承载若干租户或独立租户）。
- 独立的对象存储前缀/桶、缓存、搜索/向量索引、审计落盘路径。
- 独立的 GPU/推理容量（如该 Cell 提供 AI 推理）。
- 独立的可观测性采集、告警、发布窗口与容量预算。

**Cell 边界原则：**

1. 一个租户在正常运行时**只属于一个 Home Cell**；跨 Cell 不做同步东西向调用。
2. 控制面可读多个 Cell 的聚合元数据，但不能跨 Cell 读候选人内容。
3. 不同 Cell 使用独立数据库、独立消息、独立密钥域；一个 Cell 的数据库/队列/网关故障不影响其他 Cell。
4. Cell 大小有上限；超过容量水位或出现持续热点租户，扩容或迁移租户，而不是无限堆大。
5. 大客户、强监管客户、BYOK 客户进入独立 Cell（Silo）；多个大客户之间做 anti-affinity，不能全部塞进同一个 Cell。

---

## 3. 服务拆分与职责边界

### 3.1 拆分原则

- 按**领域边界**和**独立伸缩需求**拆，不按表拆。
- 一次业务写操作所需的事务一致性留在同一服务/同一数据库中。
- 跨域通过 API + 事件 + 工作流，不做共享表、不共享数据库连接。
- 服务拥有自己的数据；其他服务只能通过接口读取。
- 先 10–15 个部署单元起步，避免“分布式单体”；后续按热点拆分。

### 3.2 目标服务清单

| 服务 | 核心职责 | 独占数据（示例） | 关键交互 | 伸缩特征 |
|---|---|---|---|---|
| `public-api` | 公开 careers、公开申请、候选人同意、公开 webhook 入口 | 最小会话/验证码缓存 | 调 recruiting/interview/media；强限流与反滥用 | 高并发读、公网暴露 |
| `web-bff` | 登录后 Web BFF、聚合页面、上传签名、查询编排 | 无候选人数据 | 调各领域服务；只做编排不持久化业务数据 | 无状态、跟随 RPS |
| `identity-service` | 登录、会话、MFA、OIDC/SAML、SCIM、API Key、角色/权限 | 用户、会话、MFA、API Key、SSO/SCIM 配置 | 发内部 JWT；调 tenant-service 取租户策略 | 认证高峰、安全敏感 |
| `tenant-service` | 租户目录、套餐/配额、特性、租户解析、放置元数据 | 租户元数据、订阅/配额配置、cell 映射 | placement 协作；控制面读 | 低频写、高频解析缓存 |
| `recruiting-service` | 职位、发布、渠道、候选人、申请、阶段、人才库、Offer | jobs/postings/channels/candidates/applications/offers/talent | 发领域事件；调 integration、interview | 读写混合、按租户分片 |
| `interview-service` | 面试会话、排期、观察员、同意状态、面试流程状态 | sessions、interview_proposals、observers、consent 状态 | 调 media、evidence；调 workflow | 中等读写、状态机 |
| `media-service` | 上传、签名 URL、对象存储元数据、病毒扫描、音频资产 | 音频对象元数据、上传任务 | 调对象存储；发 media.uploaded | 大文件、带宽敏感 |
| `transcription-service` | ASR 任务执行、供应商适配、重试、transcript/segments | transcripts、segments、ASR 任务 | 消费媒体事件；调模型网关/ASR；发 transcript.completed | 异步、突发、按租户配额 |
| `evidence-service` | Rubric、评估草稿、证据引文、人工复核、评分提交、导出 | rubrics、evaluations、evaluation_items、evidence、exports | 消费 transcript；调 agent-service | 中高读、版本化 |
| `agent-service` | Agent Run、Job Intake、Screening、Sourcing、Candidate Brief、Copilot | agent_runs、工具调用/步骤元数据 | 调模型网关、领域服务、memory-service | 突发、重试、长耗时 |
| `model-gateway` | 模型/ASR 供应商路由、租户策略、配额、限流、脱敏、成本核算 | 路由配置、配额租约、调用元数据（不存原始候选人内容） | 出站到供应商；发用量事件 | 高并发、外部依赖 |
| `memory-service` | 租户 Hiring Memory、向量检索、租户命名空间 | memory 条目、向量索引元数据 | 供 agent 使用；强租户过滤 | 向量查询、可按租户扩 |
| `metering-service` | 用量事件摄取、AI 小时/ASR 分钟/Token 计量、额度判断 | 用量事件、聚合、配额租约 | 汇入 billing；供控制面/租户看板 | 高写入、事件流 |
| `billing-service` | 套餐、周期账单、发票、付款意图、收款、退款、账本 | invoices、payment_intents、payments、refunds、ledger | 调 metering；供平台/租户账单 | 低频、强一致性 |
| `audit-service` | 审计事件消费、只追加存储、查询、导出、哈希链/归档 | 审计事件、导出任务、WORM 归档索引 | 各服务异步写审计；租户/平台查询 | 高写入、不可变 |
| `notification-service` | 通知模板、发件箱、邮件/短信/站内信投递、重试 | notifications、模板、投递状态 | 消费领域事件；调外部渠道 | 异步、外部依赖 |
| `integration-service` | ATS、招聘平台、日历、Webhook 连接器；凭证引用与同步光标 | 连接配置、外部 ID 映射、同步任务 | 出站走 egress；发导入事件 | 连接数大、长任务多 |
| `workflow-service` | 长流程编排（转写→证据→复核→通知等）、补偿、超时 | 工作流状态由 Temporal 持有；业务数据仍在领域服务 | 调各服务；按租户隔离 task queue | 长耗时、重试 |
| `platform-api` | 平台经营、租户管理、聚合用量、平台审计查询 | 无候选人内容；仅聚合/租户元数据 | 调 tenant/metering/billing/audit | 低频、只读聚合 |

> 说明：`recruiting-service` 下可再拆分 `offer-service`、`talent-service` 等，但只有在独立伸缩、独立团队或一致性边界明确后才拆；不要为了“看起来微服务”拆。  
> `identity-service` 与 `tenant-service` 可以共享同一部署单元起步，但数据所有权仍必须清晰。

---

## 4. 租户模型与 Cell 放置

### 4.1 租户分级

| 等级 | 计算/网络 | 数据 | 密钥 | 典型客户 |
|---|---|---|---|---|
| Standard（Pooled） | 共享 Cell、共享服务 | 共享数据库分片，RLS 强制隔离 | 平台 KMS + 租户数据密钥；可选字段级加密 | 中小客户、高密度 |
| Bridge | 共享 Cell、独立配额 | 独立 schema 或独立 database（或独立分片） | 租户独立数据密钥；可选 CMK | 中大客户、数据边界要求较高 |
| Silo | 独立 Cell 或独立集群/命名空间 | 独立数据库集群/对象存储桶 | 客户自有 KMS/HSM 密钥（BYOK）；可专属 GPU | 大客户、强监管、数据驻留 |

### 4.2 租户描述符（由控制面维护）

```json
{
  "tenant_id": "tnt_...",
  "status": "active",
  "region": "cn-east",
  "home_cell": "cell-a-01",
  "shard": "pg-shard-03",
  "isolation": "pooled",
  "data_residency": "cn-east",
  "dr_region": "cn-north",
  "key_ref": "kms://.../tenant/...",
  "quota_profile": "business",
  "feature_flags": ["ai_screening", "sso"],
  "support_access": "disabled"
}
```

### 4.3 放置与搬迁

- **放置服务**根据 region、数据驻留、隔离等级、容量、租户标签、GPU 需求做 bin packing；大客户与关键租户做 anti-affinity。
- **路由缓存**：边缘缓存 `tenant_id → home_cell`，带 TTL 与 stale-if-error；控制面不可用时，已有租户继续使用缓存路由，避免控制面成为业务请求的单点。
- **租户搬迁**：只在维护窗口进行；冻结写入 → 复制数据库/对象元数据 → 校验 → 切换路由 → 解冻 → 观察；必须支持回滚/回切。
- **Cell 疏散**：容量告警、故障、升级或安全事件时，将租户迁移到备用 Cell；不使用“全量双活”作为默认，避免运维复杂度失控。
- **容量水位**：Cell 达到 CPU/DB 连接/队列积压/租户密度阈值时停止接收新租户，并触发扩容或拆分。

### 4.4 多租户成员关系

- 一个用户可属于多个租户；JWT 中必须只带**当前 active_tenant_id**，并带 `membership_id`。
- 业务请求的租户上下文 = 已验证 JWT 的 active tenant；禁止通过修改 URL 或 Header 切换租户。
- 平台管理员不是租户成员；默认只能访问聚合经营数据，不能读候选人内容。
- 支持“受控支持访问”：租户批准、限时、最小权限、逐项审计、默认只读；禁止长期 impersonation。

---

## 5. 请求链路与 Service Mesh

### 5.1 请求主链路

```text
Client
  → Global DNS / Anycast LB
  → Region Edge（TLS、WAF、租户路由、限流）
  → Cell Ingress Gateway（JWT 校验、租户/主机匹配、认证）
  → BFF / Public API（会话/权限、签名租户上下文）
  → 领域服务（mTLS、服务身份、资源级授权）
  → 数据库（每个事务 SET LOCAL 租户上下文 + RLS）
  → 对象存储 / Kafka / Temporal / GPU / 外部供应商
```

关键校验：

1. 入口校验 Host/Path 与 JWT 中的租户一致；API Key 与租户绑定；不一致直接拒绝。
2. BFF 生成短时内部请求上下文（audience、scope、tenant_id、user_id、request_id），只允许内部服务验证。
3. 服务侧做“资源所有权 + 角色/属性”授权，Mesh 的 L4/L7 策略只做粗粒度服务间访问控制。
4. 所有数据库访问必须显式携带租户上下文；缺上下文返回 500/拒绝，不能“默认查全量”。
5. 所有外部访问经 egress gateway，按租户/供应商做白名单、密钥引用与审计。

### 5.2 Mesh 数据面设计

- **Ambient 模式**：ztunnel 负责 L3/L4 的 mTLS、认证、L4 授权与遥测；需要 L7 策略的命名空间/服务部署 waypoint，处理 HTTP 路由、L7 授权、流量管理。
- **身份**：每个工作负载获得 SPIFFE 身份；短期证书自动轮换；避免静态服务账号。  
  身份只证明“哪个工作负载”，请求内仍要有用户/租户授权。
- **默认拒绝**：所有命名空间/服务默认拒绝南北和东西流量；按调用关系逐条放通；新增依赖需要显式策略。
- **STRICT mTLS**：禁止 PERMISSIVE 长期存在；上线初期可以在单个低敏环境验证，但不能带到生产长期状态。
- **控制面隔离**：每个 Cell/Region 使用独立 Mesh 控制面或至少独立的信任域；不要构建跨 Region 的大 Mesh 平面。控制面故障时数据面继续用最后配置运行，但不应依赖运行时动态策略查询完成关键鉴权。
- **多集群**：Cell 之间不做同步东西向调用；跨 Cell 仅通过控制面 API / 异步复制 / 受控管理接口，避免故障域互相拖拽。
- **Waypoint 使用范围**：仅对需要 L7 授权/路由的命名空间启用；不要给所有服务无条件加 L7，控制延迟与运维成本。
- **可观测**：ztunnel/waypoint 的遥测接入 OTel；保留调用方/被调方服务身份、租户上下文（脱敏）、状态码与延迟。

### 5.3 出口与外部依赖

- 所有 AI 供应商、ATS、招聘平台、邮件/短信、Webhook 出口统一走 egress gateway。
- 目的地白名单 + DNS 固定 + TLS 校验；禁止应用 Pod 任意访问公网。
- 供应商密钥放 KMS/Secrets Manager，由 egress/model-gateway 按租户引用；不把租户密钥写入应用日志。
- 出口请求按租户限流、脱敏、记录用量；对 ATS 等外部接口做超时、重试、熔断、幂等键。
- 供应商数据保留与训练条款作为入网准入条件；不允许未审批的供应商直连。

### 5.4 流量治理

- 超时、重试、熔断、并发池必须按依赖配置；重试只对幂等请求启用，带抖动与上限。
- 失败隔离按“服务 + 租户 + 依赖”三个维度：慢租户不应拖慢同 Cell 其他租户；供应商慢调用应触发熔断/回退。
- 服务间调用使用 deadline 传播；超时后取消下游工作，避免资源泄漏。
- 限制请求体/分页大小/并发连接，防止大请求拖垮 Cell。

---

## 6. 数据隔离与存储架构

### 6.1 数据库拓扑

- 每个 Cell 有多个 PostgreSQL 分片；分片承载多个 pooled 租户。
- **Pooled**：同库同 schema 共享表 + RLS；`tenant_id NOT NULL`，所有业务索引以 `tenant_id` 为前导或包含它。
  - 业务角色不得是表 owner、不得有 `BYPASSRLS`；迁移角色与应用角色分离。
  - 每个事务开始处 `SET LOCAL app.tenant_id = '...'`；使用 RLS 的 `current_setting('app.tenant_id', true)`。
  - 查询缺少租户上下文直接失败；不提供“全局租户视图”给业务角色。
- **Bridge**：独立 schema 或独立 database；每租户独立 DB 角色；可通过连接池按租户路由。
- **Silo**：独立数据库集群；独立密钥；可独立恢复/升级/放置。
- **连接池**：PgBouncer transaction pooling；**不使用会话级租户变量**，因为连接可能被下一个租户复用；租户上下文必须在每个事务内设置。连接池按租户/服务设上限，避免一个租户占满整个 Cell 的连接。
- **跨租户查询**：业务路径禁止；平台聚合通过 metering/分析管道，不直接查业务库。
- **CDC/分析**：通过 outbox/CDC 进入分析仓，字段最小化、脱敏、列级权限；分析仓按 region/数据驻留部署；平台只能看聚合。

### 6.2 数据隔离检查表

| 层 | Std Pooled | Bridge | Silo | 必须验证 |
|---|---|---|---|---|
| 身份/授权 | JWT 租户 + RBAC/ABAC | 同左 | 同左 | 跨租户 token 被拒、资源所有权校验 |
| 网络 | mTLS + 默认拒绝 | 同左 | 独立 Cell/网络策略 | 非授权服务不能调；出口白名单 |
| 计算 | 共享 Pod | 共享 Pod + 配额 | 独立 Cell/节点池 | 单租户不能打满 CPU/内存/连接 |
| 数据库 | RLS + 事务上下文 | schema/db 隔离 | 独立集群 | 负向测试：无上下文查询失败、跨租户查询 0 行 |
| 缓存 | 租户命名空间 | 独立前缀/实例 | 独立实例 | 不串 key、不缓存未授权数据 |
| 队列/事件 | 按 tenant_id 分区 + 公平调度 | 同左 | 独立 topic/namespace | 事件 envelope 校验、DLQ 不带错租户 |
| 对象存储 | 桶/前缀 + 签名 URL | 独立前缀/桶 | 桶 + BYOK | 越权 URL 失效、病毒扫描、生命周期 |
| 搜索/向量 | 租户过滤 + 命名空间 | 独立索引/命名空间 | 独立集群 | 检索结果无跨租户、embedding 可删除 |
| AI/模型 | 网关租户配额 + 供应商隔离 | 同左 | 专属推理/BYOK | 不跨租户 prompt/cache；无训练复用 |
| 可观测 | 租户标记 + 脱敏 | 同左 | 独立日志流 | 日志/指标/追踪不泄露 PII |
| 审计 | 只追加 + 租户隔离 | 同左 | 独立 WORM | 不可篡改、租户只能看自己 |
| 计费 | 租户用量/账单隔离 | 同左 | 独立账本/对账 | 不串账、可追溯 |

### 6.3 RLS 实施细节

```sql
-- 迁移角色（拥有表）与应用角色（无 owner / 无 BYPASSRLS）分离
ALTER TABLE applications ENABLE ROW LEVEL SECURITY;
ALTER TABLE applications FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON applications
  USING (tenant_id = current_setting('app.tenant_id', true)::uuid)
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true)::uuid);

-- 应用事务：先设置租户上下文，再查询/写入
BEGIN;
SET LOCAL app.tenant_id = '...';
SELECT ... FROM applications;
COMMIT;
```

约束：

- 表必须有 `tenant_id` 且非空；子表也需要（或通过外键+RLS 确保，但为避免 join 漏洞，优先冗余 `tenant_id`）。
- 所有应用角色都不能执行 `SET ROLE` 切到 owner；CREATE/DDL 权限只给迁移角色。
- RLS 性能需要压测：对租户列建复合索引，检查执行计划；不要因为 RLS 导致全表扫描。
- 每个 CI 运行“跨租户负向测试矩阵”：缺租户上下文 → 失败；A 租户 token 查 B 租户资源 → 拒绝；直接 SQL 越权 → 0 行；API Key 跨租户 → 403。
- 数据库参数、备份、监控等管理操作必须通过受控运维平面，不通过业务应用。

### 6.4 数据库隔离等级演进

- 标准租户：Cell 内共享 shard + RLS；需要高密度。
- 中大型租户：独立 schema 或独立 database；降低“一个应用查询遗漏 filter”的风险。
- 大客户：独立 Cell、独立数据库集群、独立 KMS；可以独立恢复、独立升级、独立容量。
- 租户迁移不改变对外 `tenant_id` 与 URL；通过 placement 元数据完成。

### 6.5 对象、缓存、搜索、向量、分析

- **对象存储**：每 Cell 独立桶/前缀；对象 key 必须包含 `tenant_id`；只为短时签名的下载 URL；服务端不暴露 bucket 直链；音频/转录按保留策略删除；SSE-KMS，Silo 租户使用客户密钥。
- **缓存**：Redis 只做加速，不作为数据源；key 必须带 `tenant:{id}:` 前缀；缓存实例按 Cell 隔离；Silo 独立实例；禁止把全量跨租户列表放缓存。
- **搜索**：按 Cell 分索引，查询强制租户过滤；Silo 独立索引；索引重建/同步从租户数据源进行，不跨租户。
- **向量**：每租户命名空间/collection；检索带租户过滤；Silo 独立向量库；嵌入删除纳入 DSR；不把跨租户相似检索作为产品能力。
- **分析仓**：从事件/CDC 汇聚，不接原始转录；平台经营看聚合，租户看自己；行级/列级访问控制；保留期与生产库分开。
- **审计**：审计与业务库分离；只追加；哈希链/签名；WORM 归档；平台审计与租户审计查询域隔离；审计事件只存必要引用，不复制转录原文。
- **备份/恢复**：shard 级 PITR；租户级恢复通过克隆 shard/逻辑导出实现；定期恢复演练；Silo 可独立恢复；备份加密与保留策略按等级区分。

### 6.6 删除权与数据生命周期

- 同意撤回/删除请求由 workflow 编排：定位所有服务中的数据 → 逻辑删除/物理删除 → 删除对象/向量/缓存/导出 → 生成删除证明 → 审计（不保留被删内容）。
- DSR 需可查询进度、可重试、可补偿；被 audit 保留的最小元数据要明确法律依据与保留期。
- 备份中的删除：按备份保留期自动过期；必要时应支持从备份中排除/清除指定租户，或对备份加密并销毁租户密钥。
- 数据驻留：租户数据只落在指定 region/Cell；控制面只保留路由/账单所需最小元数据；跨区复制必须合同允许。

---

## 7. AI 与 Agent 平台架构

### 7.1 模型网关（Model Gateway）

所有 LLM/ASR/Embedding 调用统一经 `model-gateway`：

- **租户策略路由**：按租户/地区/套餐选择供应商、模型、区域；支持主备切换。
- **配额与限流**：租户 RPM/TPM、AI 小时、并发、GPU 配额；硬额度在请求准入处拒绝，不先调用后计费。
- **密钥隔离**：供应商密钥按 Cell 存入 KMS/Secrets Manager；不写配置/日志；Silo 可用客户密钥/专属部署。
- **数据最小化**：敏感字段脱敏；不在网关持久化原始 prompt/response；如需调试采样，必须显式策略、短保留、租户授权、加密。
- **成本与计量**：每次调用记录租户、模型、tokens、ASR 分钟、耗时、错误，写入 metering；不把成本元数据当候选人内容。
- **供应商治理**：DPA、数据保留/训练条款、区域、可用性、变更通知；外部供应商故障时熔断、排队、降级到可用模型或人工模式。
- **禁止静默 Mock**：生产环境无密钥/配置错误必须显式失败；Mock 只允许显式开关的开发/测试环境。

### 7.2 推理与 GPU

- **共享推理池**：标准租户共享 GPU；请求级隔离；GPU 节点不持久化租户数据；临时卷用完清理；模型缓存共享但租户数据不跨请求保留。
- **专属推理**：Silo/大客户使用专属 GPU 节点池/模型实例；独立配额与升级窗口。
- **公平调度**：按租户权重/优先级/运行时间排队；限制单个租户的并发与批处理大小；支持取消与超时；防大任务饥饿。
- **模型版本**：生产模型固定版本；模型变更走 canary + 评测；保留回滚；评测集不混入未授权租户数据。
- **安全**：Prompt 注入与工具滥用防护；模型输出不直接执行写操作；外部动作必须经过审批/服务授权；不把模型输出当事实写入证据，必须有引文校验。

### 7.3 Agent Runtime

- `agent-service` 只负责 Agent 运行、步骤、工具调用与状态；不直接拥有候选人/面试数据。
- 工具调用通过内部 API + mTLS + 服务身份；每个工具都重新校验 `tenant_id` 与用户权限（防止 Agent 成为 confused deputy）。
- Agent Run 记录：租户、触发人、工具、模型、成本、输入引用（不复制敏感原文）、输出、审批状态；与审计服务关联。
- 证据引文必须回查来源、逐字校验；不满足就标为缺口；不做自动录用/淘汰。
- 对外的发布、发送、Offer、联系候选人等动作必须由人批准。
- 按租户隔离向量/记忆；检索结果写入前校验租户；跨租户测试纳入 CI。

### 7.4 长流程编排

- 用 Temporal 编排：媒体上传确认 → 病毒扫描 → ASR → 证据抽取 → Agent 草稿 → 人工复核提醒 → 提交/导出。
- 工作流 ID 包含租户与业务 ID；Pooled 共享 namespace（按 tenant 做 task queue/权重），Silo 可独立 namespace。
- 工作流 payload 只放业务引用/ID，不放原始音频、转录全文；需要时由活动调用服务读取，减少 Temporal 历史中的敏感数据。
- 保证幂等：工作流/活动使用幂等键（tenant + business id + attempt）；外部供应商任务要能按 provider job id 查询/取消。
- 失败补偿：重试、超时、退避、DLQ、人工介入；失败不丢音频与已同意记录；不重复计费。

---

## 8. 扩展性、容量与“吵闹邻居”

### 8.1 水平扩展

- 服务无状态优先；状态放 DB/Kafka/Temporal/对象存储；应用 Pod 可随时扩缩。
- 按服务独立 HPA：CPU/内存/自定义队列长度/RPS/延迟；BFF 与 API 接垂直扩，Worker 按积压扩。
- 数据库：按租户分片；读多写少场景使用只读副本；分析不压主库。
- 事件：分区数量按 Cell 规划；消费者按分区并行；按租户分区保序。
- 长耗时任务：队列 + 工作流，不阻塞入口；入口只做准入/接受，不等 AI 完成。

### 8.2 每租户限流与配额

- **入口限流**：按租户、用户、API Key、IP、接口；令牌桶 + 并发上限；429 带 `Retry-After`。
- **资源配额**：每租户 DB 连接池、消息并发、队列积压、Worker 并发、文件上传大小/频率、GPU 并发、模型并发。
- **AI 配额**：AI 小时/ASR 分钟/Token/并发；支持软限制（提醒）与硬限制（拒绝），准入前做配额租约，避免超卖。
- **公平调度**：权重队列；一个租户的大批量任务不能阻塞其他租户；低优先级可被抢占/延后。
- **隔离策略升级**：持续热点/大流量租户自动告警，评估迁移到独立 shard 或 Cell；不要等到影响其他客户才处理。

### 8.3 容量与压测

- 每个 Cell 有容量预算：CPU、内存、DB 连接/IOPS、Kafka 吞吐、对象存储带宽、GPU 显存、外部模型配额。
- 通过压测确定每 Cell 的“安全水位”（建议保留 30% 突发余量），再设定新租户接入阈值。
- 压测场景必须包含：单租户大流量、全局混合流量、长任务堆积、供应商慢响应、Cell 逃逸失败、数据库主从切换。
- 容量指标：p95/p99、错误率、队列等待、DB 慢查询、租户连接占比、GPU 排队时长、AI 小时消耗速率。
- 使用负载测试 + 影子流量/回放验证；大版本发布前做 Cell 级演练。

---

## 9. 安全、合规与治理

### 9.1 身份与授权

- 租户 SSO：每租户可对接 OIDC/SAML；SCIM 目录同步；MFA；API Key 哈希存储、scope 最小化、轮换、吊销。
- 角色模型：平台角色 vs 租户角色；资源级权限；观察员逐场授权；审计员只读审计；平台管理员默认不读业务内容。
- 用户多租户成员关系：签发短时令牌，包含 active tenant 与 membership；租户切换需重新授权并审计。
- 服务身份：SPIFFE/SPIRE 或 Mesh 工作负载证书；云资源用 workload identity，避免静态云密钥。
- 授权策略：Mesh 粗粒度（服务调用）+ 服务细粒度（资源所有权/角色/属性）；推荐 policy-as-code + 单元测试；关键策略变更需评审。
- 特权访问：break-glass 限时、双人审批、全量审计；支持访问需租户授权；禁止共享账号。

### 9.2 加密与密钥

- 传输：外部 TLS 1.3；内部 mTLS；数据库 TLS；对象存储 HTTPS；禁止明文内部流量。
- 静态：DB/对象/队列/备份加密；KMS 管理密钥；应用层敏感字段信封加密（如音频引用、PII 字段）；Silo 支持 BYOK/CMK。
- 密钥轮换：定期 + 事件驱动；密钥版本保留以支持解密；KMS 权限分离；禁止密钥进代码/镜像/日志。
- 机密管理：Vault/云 Secrets Manager + External Secrets；按租户隔离引用；应用只拿短期凭证；审计读取。
- 供应链：镜像签名、SBOM、依赖扫描、准入控制；Mesh/控制面/GPU 驱动也要有补丁 SLA。

### 9.3 威胁模型与控制（重点）

| 风险 | 场景 | 控制 |
|---|---|---|
| 跨租户读取 | 某接口漏 tenant filter / IDOR | JWT+资源授权；RLS；仓库层强制上下文；负向测试；审计 |
| 租户伪造 | 改 Header/URL 进入别的租户 | 不信任 Header；Host/token/API Key 三方一致；签名内部上下文 |
| 缓存串数据 | 缓存 key 未带租户 | 统一 key 前缀库；代码审查；隔离缓存；TTL |
| 队列串数据 | 消费者逐条处理但批量跨租户 | envelope 校验；按 tenant 分区；每消息上下文；DLQ 隔离 |
| 对象越权 | 签名 URL 被转发/枚举 | 短 TTL、租户绑定、随机 key、下载鉴权、审计 |
| AI 串数据 | 共享 prompt cache/向量索引/供应商侧批处理 | 租户命名空间；供应商隔离；不跨租户复用；网关策略与测试 |
| 供应商泄露 | 未授权数据留存/训练 | DPA/区域/保留条款；数据最小化；专属部署选项；审计供应商访问 |
| 日志泄露 | 日志/trace 记录转录、PII、token | 结构化字段白名单；脱敏；采样策略；访问控制；禁止密钥日志 |
| 管理员滥用 | 平台人员查看候选人 | 默认无内容权限；受控支持访问；租户批准；审计；分离职责 |
| SSRF/出口滥用 | ATS/Webhook 连接内网地址 | egress 白名单；DNS 固定；禁止内网 CIDR；TLS 校验 |
| 供应链 | 恶意镜像/依赖 | 签名、SBOM、扫描、准入、最小基础镜像 |
| DoS/吵闹邻居 | 单租户大量任务/上传/LLM | 多层限流、配额租约、公平队列、bulkhead、Circuit breaker |
| 模型输出误导 | 幻觉进入证据/决定 | 引文逐字校验、缺口标注、人工复核、禁止自动录用/淘汰 |

### 9.4 合规与运营

- 数据驻留/跨境：租户级 region 固定；控制面最小元数据；跨区备份需合同允许。
- DPA/子处理商：供应商清单、区域、数据用途、保留期；变更通知。
- 候选人同意：按目的（录制/转写/AI 评估）；撤回后删除；证据链保留最小审计元数据。
- 数据保留：按租户配置保留期；到期自动清理；备份保留与删除策略一致。
- 安全认证：ISO 27001/SOC 2/等保等按目标市场推进；渗透测试、漏洞管理、事件响应、BCP/DR 演练。
- 可证明隔离：将“租户隔离测试套件”作为发布门禁，而不是口头承诺。

---

## 10. 可观测性、计量与成本

### 10.1 可观测性

- OpenTelemetry 统一 traces/metrics/logs；trace context 贯穿入口、Mesh、服务、消息、工作流。
- 租户维度：请求指标带 `tenant_id`（高基数需聚合/采样策略）；日志带租户与请求 ID，但转录原文/PII 不入日志。
- 平台看板按 Cell/Region/服务；租户看板只展示自己的用量、延迟、错误；平台管理员看聚合。
- SLO：可用性、延迟、错误率、队列等待、工作流成功率、AI 任务成功率、供应商错误率；按租户/Cell 做 burn rate 告警。
- 审计：业务审计与运行监控分离；审计不可改；查询/导出有权限与审计。
- 关键告警：跨租户访问被拒激增、RLS 策略异常、密钥轮换失败、Cell 容量、DB 连接耗尽、队列积压、GPU 排队、供应商限额、证书过期。

### 10.2 计量与成本

- 计量事件：AI 小时、ASR 分钟、LLM tokens、GPU 秒、存储 GB/月、请求数、导出量、通道调用。
- 计费延迟可接受，但硬配额必须在准入处保证；计量服务应有本地聚合/重试/对账，避免漏记。
- 按租户/Cell 出成本账单，用于定价、容量规划和异常排查；不把成本数据与候选人内容混在一起。
- 成本护栏：模型路由、缓存、限制最大输出、批量大小、GPU 调度、对象生命周期、供应商折扣。

---

## 11. 可靠性、灾备与迁移

### 11.1 故障域矩阵

| 故障 | 影响 | 设计响应 |
|---|---|---|
| 单 Pod/服务实例 | 局部请求失败 | 多副本 + 自动重启 + 重试（幂等） |
| 单服务不可用 | 依赖该服务的功能 | 熔断/降级/队列缓冲；非关键功能不拖垮核心 |
| PostgreSQL 主库 | 该 shard 读写 | 自动 failover；应用重连；只读副本读；RPO 由复制决定 |
| 单 Cell | 该 Cell 全部租户 | 独立 Cell 隔离；备用 Cell/DR；租户迁移/路由切换 |
| 单 Region | 该 Region 全部租户 | 多 Region Cell；控制面/路由故障转移；数据驻留约束下选择 DR |
| Mesh 控制面 | 新策略/路由变更暂停 | 数据面继续运行；预置故障策略；不依赖控制面实时决策 |
| Kafka/Temporal | 异步任务延迟 | 多副本；队列积压告警；可暂停入口；重放/重试；幂等 |
| AI 供应商 | AI 功能失败/延迟 | 熔断、备用供应商、队列化、人工模式；不阻塞面试记录与评审 |
| 对象存储 | 上传/下载失败 | 重试、分片、备用；音频保留本地待重试；不丢已同意数据 |
| 密钥服务 | 无法解密/签名 | 缓存已授权凭证（短期）；降级拒绝敏感写入；告警与演练 |

### 11.2 多区域策略

- 每个 Region 部署至少两个 Cell；租户按数据驻留选 Home Region/Cell。
- 标准租户默认 Active-Passive（跨 Region 备份/热备），企业可要求 Active-Active 的只读/无状态部分；写路径跨区双活不作为默认，避免一致性复杂度。
- 跨区复制策略按数据等级：DB PITR/备份、Kafka 跨区复制、对象存储复制、密钥备份；租户可以选择。
- 路由切换：DNS/边缘缓存 TTL 与健康检查；切换前确认数据复制延迟在 RPO 内。
- 定期演练：Cell 宕机、DB failover、Region 切换、租户恢复、密钥不可用、供应商长时间故障。

### 11.3 发布与变更

- GitOps：环境/配置/策略版本化；镜像签名；SBOM；准入校验。
- Cell 级渐进发布：internal → canary 租户 → 10% Cell → 全部 Cell；失败自动回滚或停止推进。
- 功能开关按租户/Cell 灰度；大客户单独批次；避免给所有租户同时上 AI 模型变更。
- 数据库迁移：expand/contract、向后兼容、先迁移角色/RLS、再切代码；避免长锁表；每次迁移可回滚/前滚。
- 修改 Mesh/授权/RLS 策略视同代码变更，必须测试与评审。

### 11.4 从当前单体迁移（Strangler Fig）

**原则：不搞一次性大爆炸；先把租户边界做对，再把部署边界拆开。**

| 阶段 | 动作 | 退出条件 |
|---|---|---|
| 0. 基线与约束 | 固化租户隔离不变量；建立跨租户负向测试；统一 tenant_id/请求上下文；梳理数据所有权 | 自动化隔离测试在旧单体上先跑通；确定 Cell 边界与容量模型 |
| 1. 平台化底座 | PostgreSQL 替换 SQLite；引入 outbox/inbox；K8s + 入口 + Istio L4 mTLS；KMS/Secrets；OTel；GitOps | 单体在 Mesh 内运行，mTLS STRICT；DB RLS 启用；CI/CD 可回滚 |
| 2. 分离边界与只读路径 | 拆 `public-api`/`web-bff`/`identity`/`tenant`；公开 careers 与内部 API 分离；边缘租户路由与限流 | 公网入口独立限流；登录/权限服务独立伸缩；租户解析缓存可降级 |
| 3. 异步优先 | 媒体上传/转写/证据/Agent 从请求链路移出；Kafka + Temporal；事务 outbox；租户公平队列 | 长任务不占同步线程；失败可重试；队列/工作流可观测 |
| 4. 写域拆分 | recruiting/interview/offer 按领域拆；数据库按服务拆分；跨域事件/补偿；拆掉共享表 | 无跨服务数据库访问；领域事件可重放；跨租户测试全绿 |
| 5. 单元化与迁移 | Cell 化部署；租户 placement；DB 分片；对象/队列/GPU 按 Cell；Silo 客户试点 | 单 Cell 可独立故障/升级；租户可搬迁；DR 演练通过 |
| 6. 规模化运营 | 多 Region、容量与成本、自动化搬迁、企业 BYOK、供应商治理、持续混沌演练 | SLO/成本/合规审计达标；大客户可独立 Cell |

**迁移期硬规则：**

- 任何新功能先按目标边界设计，不再往单体里新增共享表/共享状态。
- 不启用“双写不一致”的捷径；需要跨服务数据用事件/读模型，或先合并事务边界直到可拆。
- 旧/新路径并行时，必须可回切、可观测、可对账；灰度按租户。
- 没有跨租户测试、RLS 负向测试、DR 演练之前，不接企业/敏感客户。

---

## 12. 关键决策记录（ADR 摘要）

| 决策 | 选择 | 原因 | 代价/缓解 |
|---|---|---|---|
| 隔离单位 | Cell-based | 故障/噪声/数据驻留/渐进发布；比单一全局集群更适合大客户 | 需要 placement、路由、搬迁与 Cell 容量管理 |
| Mesh | Istio ambient + waypoint | L4 mTLS 无 sidecar 开销；按需 L7 授权；生态成熟 | 需运维控制面/升级/waypoint 规划；避免全量 L7 |
| 数据库隔离 | Pooled RLS + Bridge/Silo | 密度与隔离兼得；按客户价值升级 | RLS 性能/管理复杂度；必须严格角色与测试 |
| 一致性 | 领域事件 + outbox + Temporal | 跨服务异步、长流程可恢复；避免分布式事务 | 最终一致性、幂等、去重、DLQ/补偿设计 |
| 消息 | Kafka | 高吞吐、持久、可重放、分区排序 | 运维/分区/租户公平调度复杂度 |
| 工作流 | Temporal | 长流程重试/超时/补偿/可观察 | 自建/托管成本；工作流 payload 需最小化 |
| AI 接入 | 中央 Model Gateway | 配额、成本、路由、脱敏、供应商治理集中 | 网关成为关键路径；需多副本/熔断与 fallback |
| 租户上下文 | 签名 JWT + DB RLS | 防 header 伪造/漏过滤；可证明隔离 | 改造所有查询/服务；需要静态检查与测试 |
| 多租户路由 | 边缘缓存 + Home Cell | 控制面故障时仍可服务；避免大 Mesh | 搬迁与缓存一致性；必须有 stale-if-error |

---

## 13. 落地前必须补齐的验证门禁

1. **隔离门禁**：跨租户 API/DB/缓存/队列/对象/向量/日志全套负向测试；任何 RLS/策略变更必须跑。
2. **租户噪声门禁**：压测单租户打满 CPU/DB 连接/队列/GPU/模型配额时，其他租户 p95 不退化。
3. **Cell 故障门禁**：Cell 宕机、DB failover、Mesh 控制面故障、Kafka/Temporal 故障；验证影响范围与恢复时间。
4. **AI 门禁**：证据引文准确率、幻觉/提示注入、供应商故障降级、配额超卖、模型版本切换回滚。
5. **数据权利门禁**：同意撤回、导出、删除、备份过期、审计保留；验证跨服务删除与证据。
6. **安全门禁**：mTLS STRICT、默认拒绝、出口白名单、密钥轮换、特权访问审计、供应链准入。
7. **可观测门禁**：租户/Cell 维度 SLO 与告警；日志无 PII/密钥；审计不可篡改。
8. **恢复门禁**：租户级恢复、Cell/Region 切换、对象存储/密钥不可用演练；RPO/RTO 有实测数据。

---

## 14. 参考

- Istio Ambient Mode Overview：https://istio.io/latest/docs/ambient/overview/
- Microsoft Azure Architecture Center — Guidance for Using Azure Database for PostgreSQL in a Multitenant Solution：https://learn.microsoft.com/en-us/azure/architecture/guide/multitenant/service/postgresql
- AWS Well-Architected — Reducing Scope of Impact with Cell-Based Architecture：https://docs.aws.amazon.com/wellarchitected/latest/reducing-scope-of-impact-with-cell-based-architecture/

---

## 15. 与当前本地 MVP 的关系

当前仓库的 `src/`、`public/` 仍是单体 MVP，目的是在无外部依赖的情况下验证业务闭环与租户权限逻辑。它是本方案的**迁移起点**，不是生产目标：

- 保留：业务能力、数据模型、角色策略、同意/审计/AI 人审边界、已有测试基线。
- 演进：SQLite → PostgreSQL + RLS；单进程 → 领域服务；同步调用 → 队列/工作流；本地文件 → 对象存储；无 Cell → Cell 化；自建身份 → 生产身份 + SSO/SCIM。
- 禁止：把 MVP 的“单进程共享数据库”直接部署给多租户客户；用 Mesh 作为唯一隔离手段；把模型密钥/租户密钥放进应用配置或日志。

---

## 16. Go + DDD 代码架构

### 16.1 分层与依赖方向

```text
cmd/
  api-gateway/        # HTTP/gRPC 入口，组装依赖
  recruiting-svc/     # 每个可部署服务一个 main
  interview-svc/
  ...
internal/
  interview/
    domain/           # 实体、值对象、领域服务、Repository 端口、领域事件
    application/      # 用例；依赖 domain 端口
    adapters/
      postgres/       # Repository 适配器；pgx + SQL + RLS
      kafka/          # 事件生产/消费
      memory/         # 测试/本地内存适配器
    transport/
      http/           # REST handler
      grpc/           # 内部 RPC
  platform/
    tenant/           # 租户上下文、Principal、成员关系
    auth/             # JWT/会话/API Key 校验
    observability/    # OTel、日志、指标
    clock/ idgen/     # 可注入的时钟与 ID 生成
    db/               # 连接池、事务 UnitOfWork（强制设置租户上下文）
pkg/                  # 可复用的非业务库（仅在稳定后开放）
migrations/           # PostgreSQL 迁移 + RLS 策略
```

**依赖规则（需在 CI 用 `go list`/import 规则检查）：**

- `domain` 不得 import `application`、`adapters`、`transport`。
- `application` 不得 import MySQL/pgx/Kafka/HTTP/Gin/LLM SDK；只依赖端口。
- `adapters` 可以 import `domain` 端口并实现它们；不得从 transport 反向依赖。
- `transport` 依赖 `application`，不直接访问 Repository。
- 每个可部署服务只暴露自己的 `application`，不暴露 `domain` 实体给外部。

### 16.2 聚合与边界

- **Interview Context**：`Session` 聚合根；`Consent`、`AudioAsset`、`Transcript`、`Evaluation` 作为该上下文内的实体/值对象，或按复杂度拆为 `Consent`、`Evidence` 子上下文。一个事务写多个聚合时，优先改为领域事件/流程编排，不做跨服务分布式事务。
- **Recruiting Context**：`Job`、`Application`、`Offer` 聚合；避免 `Job` 与 `Application` 在一个事务内频繁跨聚合写。
- **Identity Context**：`User`、`Membership`、`APIKey`；多租户成员关系是显式实体。
- **Tenant Context**：`Tenant`、`Plan/Quota` 为配置/元数据；不持有业务内容。
- **Agent / Evidence Context**：`AgentRun`、`Rubric`、`Evaluation`；AI 输出是草稿，领域状态机不允许 Agent 直接推进为“录用/淘汰”。
- 共享 `tenant.ID`、`Principal` 属于平台内核；业务上下文不得再定义第二个“租户”概念。

### 16.3 仓储、事务与 RLS

Go 没有“注解式事务”；使用显式 UnitOfWork：

```go
// application 用例内
return s.uow.WithTenantTx(ctx, tid, func(txCtx context.Context) error {
    // adapter 在事务开始处 SET LOCAL app.tenant_id = $1
    // 业务查询/写入必须只使用 txCtx；禁止传入原始 ctx 绕过事务
    if err := s.sessions.Save(txCtx, string(tid), sess); err != nil {
        return err
    }
    return s.outbox.Publish(txCtx, string(tid), event)
})
```

约定：

- `adapter/postgres` 的 Repository 方法接收 `ctx` 与 `tenantID`；实现必须验证 `tenantID` 与连接/事务内 `app.tenant_id` 一致。
- 事务内设置 `SET LOCAL app.tenant_id`，不使用会话级变量；PgBouncer 事务池复用连接时不能携带上一个租户的上下文。
- 迁移角色与业务角色分离；业务角色不得是表 owner、不得 `BYPASSRLS`。
- 不复用全局 `*sql.DB` 直接查业务表；不把 `tenant_id` 作为“可选过滤器”。
- Repository 对“不存在”与“属于其他租户”返回同一 `ErrNotFound`，避免跨租户存在性泄漏。

### 16.4 领域事件与 Outbox

- 领域事件在领域层定义（`SessionCreated`、`ConsentWithdrawn`、`EvaluationSubmitted` 等）；事件名与负载属于业务契约。
- 应用层在同一事务内写业务数据 + outbox；适配层异步投递 Kafka；消费者幂等（`tenant_id + event_id + handler` 去重）。
- 事件必须带 `tenant_id`、`event_id`、`occurred_at`、`schema_version`；消费者先校验租户，再路由。
- 消费者按 tenant 分区；一个租户的大批量任务不能阻塞其他租户；DLQ 隔离且可重放。
- 跨服务长流程由 Temporal 编排；Temporal 历史只放 ID/引用，不放音频/转录全文。

### 16.5 错误模型

- 领域错误（`ErrInvalidTransition`、`ErrForbidden`、`ErrNotFound`）由领域/应用层定义，不携带 HTTP 状态码。
- Transport 层把领域错误映射为 HTTP/gRPC 状态；禁止在领域层 import `net/http`。
- 认证/租户上下文缺失返回 401/500 关闭，而不是 403“像没权限”或 200 空数据。
- 日志与错误消息不得包含候选人 PII、转录原文、密钥、会话 token；请求 ID 贯穿。

### 16.6 Go 工程实践

- `context.Context` 作为所有应用/适配方法的第一个参数；超时和取消必须传播。
- 依赖注入在 `cmd/*/main.go` 组装，不用隐式全局单例；避免 init() 做 IO。
- 配置用结构体 + 环境变量/KMS 引用校验；启动时 fail-fast；不打印密钥。
- 并发使用有界 worker pool / errgroup；不使用无界 goroutine；按租户设并发上限。
- 可观测性：OTel 手动 instrument transport/adapter/DB；把 `tenant_id` 作为受控属性（高基数需采样/聚合，不把 PII 写入 span name/日志）。
- 测试：领域表驱动测试；应用层用内存 adapter；适配器用 testcontainers PostgreSQL；跨租户负向测试作为必跑套件；`go vet` + `staticcheck` + race detector 进入 CI。
- 不在领域层引入“框架便利”：DTO、校验注解、ORM model 不应污染实体；API DTO 在 transport 层转换。
- 每个服务一个 Go module 或单 module 多 cmd 均可；但依赖方向必须保持，避免“共享 util 变成分布式单体”。

### 16.7 当前 Go 骨架（仓库内）

本仓库已开始落地 Go + DDD 骨架，作为单体的替代目标起点：

```text
go/
├─ go.mod
├─ internal/platform/tenant/context.go     # 租户上下文（缺失即失败关闭）
├─ internal/platform/auth/context.go       # Principal / 角色 / 租户交叉校验
└─ internal/interview/
   ├─ domain/                              # Session 聚合、状态机、Repository 端口
   ├─ application/                         # 创建/列出面试用例、权限检查
   └─ adapters/memory/                     # 内存适配器（模拟 RLS 的“跨租户=not found”）
```

已包含的测试：跨租户候选人拒绝、非法状态转移、面试官创建面试被拒、租户上下文缺失失败关闭、租户隔离列表。该骨架目前只覆盖 Interview 上下文的最小切片；PostgreSQL/RLS、Kafka、Outbox、Temporal、Mesh、gRPC 与其余上下文是后续迁移工作，不会假装“已生产就绪”。

### 16.8 服务到 Go 的落地顺序

1. **平台内核**：`platform/tenant`、`platform/auth`、`platform/db`（租户事务/RLS）、`platform/observability`。
2. **Interview 切片**：domain → application → postgres adapter → HTTP/gRPC transport；替换单体的会话/同意/评估路径。
3. **Identity / Tenant**：认证、成员关系、API Key、SSO/SCIM；先支持现有角色矩阵。
4. **Recruiting / Offer**：按领域拆分，使用事件与 outbox。
5. **Media / Transcription / Evidence / Agent**：异步化，Model Gateway 独立。
6. **Metering / Billing / Audit / Notification / Integration**：事件化与只追加审计。
7. **多 Cell / Mesh**：按 §11 迁移路径；Golang 服务从一开始就按 Cell 友好（无全局状态、显式配置注入）。

