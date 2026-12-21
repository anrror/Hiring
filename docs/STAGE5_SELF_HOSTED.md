# Stage 5 — 自建（非三方）能力与端到端验证


本轮把“必须依赖第三方才能做”的部分改成**自建实现或本地可完成的等价能力**，并走完整流程与测试。

## 1. 自建了什么

### 公开招聘主页 + 申请（不依赖第三方）
- `GET /api/public/careers`：公开在招职位列表（只返回 recruiting 职位）。
- `GET /api/public/careers/:tenantSlug/jobs/:jobId`：公开职位详情 + 隐私告知。
- `POST .../apply`：必须勾选隐私告知；自动创建 candidate + application（来源 `careers_page`）；重复申请 409。
- 页面：`/careers`、`/careers/:tenantSlug/jobs/:jobId`；登录页有入口。
- 申请人同意写入 `applicant_consents` 表。

### 自建 OIDC（authorization code）
- `GET /api/oidc/.well-known/openid-configuration`、`/api/oidc/jwks`。
- `GET/POST /api/oidc/authorize`、`POST /api/oidc/token`。
- 租户 admin 可创建 OIDC client（redirect_uri 白名单、client_secret 只显示一次、哈希存储）。
- 授权码一次性、5 分钟过期、校验 redirect_uri。
- 页面：`/identity` 创建 client；OIDC 客户端 API。
- **边界**：id_token 目前是占位字符串，JWKS 为空数组；不是经过完整签名验证的生产 OIDC。没有第三方 IdP 的元数据发现/外部 IdP 联合登录。

### 自建 SCIM-like 目录
- `POST /api/scim/token`、`/api/scim/token/rotate`；只存哈希。
- `GET/POST /api/scim/v2/Users`（Bearer SCIM token）。
- SCIM 创建的用户不可用演示密码登录（随机不可用哈希）；角色默认 recruiter。
- **边界**：只实现 Users 列表/创建，不是完整 RFC SCIM（无 PATCH/删除/Group/过滤器全集）。

### 自建付款意图 / 收款 / 退款 / 账本
- 租户 admin：`POST /api/invoices/:id/payment-intents`、`POST /api/payment-intents/:id/confirm`、`POST /api/payments/:id/refund`。
- 记录 `payment_intents`、`payments`、`refunds`、`ledger_entries`，并更新发票状态。
- 页面 `/billing` 显示费用与付款；平台账单页可生成发票/标记收款。
- **边界**：这是内部账本与状态机，**不是银行/支付网关**；没有真实资金流、没有税控发票、没有对账文件。

### 自建通知发件箱
- `notifications` 表；`GET/POST /api/notifications`、`POST /api/notifications/:id/sent`。
- 职位候选人行“面试邀请”：生成面试会话 + 候选人同意链接 + 本地发件箱通知。
- 页面 `/notifications`。
- **边界**：不实际发送邮件/短信；没有对接 SMTP/短信供应商。可将 body/link 复制到企业自己的渠道。

## 2. 完整自测流程（实际跑过）

1. 公开 `/careers` 查看在招职位 → 进入职位 → 填姓名/邮箱/简历 → 勾选隐私告知 → 提交。
2. 招聘官在 `职位 → 候选人流程` 看到新申请（来源 careers_page）。
3. 招聘官创建 Offer（草稿 → 提交审批 → 批准 → 发送 → 接受/拒绝）。
4. 招聘官在候选人行点击“面试邀请” → 生成面试会话 + 同意链接 + 通知发件箱记录。
5. 候选人打开同意链接 → 分目的同意/拒绝/撤回。
6. 上传/演示转录 → AI 证据草稿 → 人工复核 → 提交 → 导出。
7. AI Hiring Desk（Job Intake）→ 批准创建职位 → 审批/发布。
8. Sourcing Agent 从本租户人才库寻源；Screening Agent 生成匹配/缺口。
9. 租户 admin 查看企业设置、API Key、MFA、OIDC client、SCIM token。
10. 租户 admin 在发票上创建付款意图并确认；账本有 payment；退款生成 debit 条目。
11. 平台管理员查看平台经营/账单/平台审计；租户接口被 403 隔离。
12. 审计员只看审计；观察员仅授权场次；面试官不能创建面试/不能进设置。

## 3. 测试结果

- `node --test test/*.test.js` → **38/38 通过**（原 33 + 自建 5）。
- 角色评审：`scripts/role-review.mjs` → 24 项，0 失败。
- UI：
  - `scripts/ui-ai-hiring.mjs` → 0 控制台错误。
  - `scripts/ui-v3-extended.mjs` → 0 控制台错误。
  - `scripts/ui-selfhosted.mjs` → 0 控制台错误（公开申请 → 通知 → 身份页 → 平台隔离）。
- 截图：`data/screenshots/50-careers.png`、`51-careers-applied.png`、`52-notifications.png`、`53-identity.png`。

## 4. 仍然不是（不要误解）

| 项 | 现状 |
|---|---|
| 真实 OIDC 签名/外部 IdP | 授权码流已实现；id_token 为占位；无 RS256 签名/JWKS；无外部 IdP 对接 |
| 完整 SCIM | 仅 Users list/create；无 PATCH/Delete/Groups |
| 真实支付/对账 | 自建账本与状态机；没有银行/支付网关/税控发票 |
| 真实邮件/短信 | 只写 local_outbox；不实际投递 |
| 专用模型训练 | 仍是 LLM + 规则；无独立训练模型 |
| 招聘平台（BOSS/猎聘/智联） | 仍需客户企业账号与官方 API/合作 |
| 生产级 | SQLite、本地文件、无分布式部署/数据驻留 |
