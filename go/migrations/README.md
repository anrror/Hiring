# 数据库迁移说明

迁移文件按文件名顺序执行一次（`schema_migrations` 记录版本）。全部迁移在真实 PostgreSQL 上由测试套件验证；生产使用 migrator 角色（表所有者）执行，应用角色 `ios_app` 只获得最小权限（RLS 强制）。

| 版本 | 内容 |
|---|---|
| 0001 | 初始 schema：身份、招聘、面试、评估、计费、审计、outbox；tenants RLS + tenant_id 隔离策略 |
| 0002 | 凭据查找函数（随后在 0004 由窄 SELECT 策略替代） |
| 0003 | 凭据查找函数所有者调整 |
| 0004 | auth_sessions / api_keys 窄 SELECT 策略（按 token/key hash） |
| 0005 | api_keys 按 id 的窄 SELECT 策略 |
| 0006 | audit_logs 全局序号 |
| 0007 | 审计序号授权 |
| 0008 | outbox dispatcher 角色（跨租户读取未发布行） |
| 0009 | dispatcher 的 outbox RLS 策略（只读未发布行，WITH CHECK 曾过宽） |
| 0010 | 修正 dispatcher UPDATE 的 WITH CHECK |
| 0011 | subscriptions / quota_policies 表、payment_intents/invoices 版本列 |
| 0012 | 平台管理员标记、platform_sessions 表、tenants 平台读取策略 |
| 0013 | tenants.version 乐观锁列 |
| 0014 | auth_sessions / platform_sessions 的服务端登出（窄 UPDATE 策略） |
| 0015 | outbox.metadata：事件归属（actor_type / actor_id）随行持久化 |
| 0016 | outbox 租约与死信：locked_until / locked_by / dead_lettered_at |
| 0017 | login_throttles：跨副本共享的登录失败计数与锁定 |
| 0018 | ios_janitor 维护角色：仅死会话（过期/已吊销）与登录限流的窄 SELECT/DELETE 策略 |
| 0019 | transcripts：按会话版本化的面试转录（RLS + 租户隔离），供评估引文核验 |
| 0020 | evaluations 每会话唯一评分卡（`uq_evaluations_tenant_session`）；撤回同意删除后重新同意仍可新建 |
| 0021 | plans 套餐目录（平台维护，应用只读）与订阅唯一活跃/账期发票唯一索引 |
| 0022 | 重申 plans 只读与 audit_logs 只追加权限（抵抗全表 GRANT 重放） |
| 0023 | hiring_memory：租户私有、人工维护的 Hiring Memory（RLS + 软停用 + 乐观锁） |
| 0024 | 公开职位站：applicant_consents 同意记录（RLS）、tenant_public_careers 窄租户公开 SELECT 策略、候选人邮箱索引 |
| 0025 | 候选人同意链接：interview_sessions 令牌哈希/过期列、consent_link_lookup 窄 SELECT 策略（按令牌哈希且无租户事务时可见） |
| 0026 | 通知本地发件箱：notifications 表（RLS、queued/sent、引用 session）、租户创建时间索引 |
| 0027 | 自建支付/账本：payments（每 intent 唯一）、refunds、ledger_entries（均 RLS、append-only，ios_app 仅 SELECT/INSERT） |

## 说明

- 不允许在迁移中删除已有策略/权限后再以更宽范围重建；新增能力一律新增迁移。
- 应用角色从不拥有 BYPASSRLS；跨租户读取需要单独角色（dispatcher / janitor），且其权限只覆盖维护表。
- `transcripts` 保存候选人语音文本，属于敏感数据：事件与审计只记录 id 与段落数，不记录文本。
