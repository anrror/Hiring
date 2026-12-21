# Stage 3 — AI Hiring OS v3.0 可执行基础实现记录

范围：把 v3.0 设计落到现有 Evidence Core 应用，形成可运行、可测试、可继续接入真实供应商的骨架。**不声称已完成生产级 AI Hiring OS。**

## 1. 已实现

### 1.1 AI Hiring OS 基础
- **AI Hiring Desk**：`/ai-desk`。一句话输入 → Job Intake Agent 生成职位/JD/Rubric/面试计划/渠道文案草稿 → 人批准后创建职位草稿。
- **AI Candidate Brief**：面试详情中 Review Agent 生成摘要、逐字证据（校验必须来自候选人转录）、缺口、建议追问，并生成 `agent_runs`。
- **Screening Agent**：职位候选人流程中“AI 筛选”生成匹配证据与缺口；不自动改变阶段、不自动拒绝。
- **Copilot**：`POST /api/copilot` 用本租户职位/申请/用量做计数型回答，带 citations；面试官只返回待复核数量。
- **Agent runs**：`agent_runs` 表、`GET /api/agent-runs`、`POST /api/agent-runs/:id/approve`；批准/拒绝留审计。
- **Hiring Memory**：租户私有记忆表/API/页面；用于 Agent 的 prompt 上下文；不跨租户。

### 1.2 招聘核心（Hiring Core 最小闭环）
- 表：`jobs`、`job_postings`、`channels`、`candidates`、`applications`。
- 职位：创建/审批/状态、发布到已连接渠道；未连接渠道会明确拒绝，不伪造发布。
- 渠道：官网/微信可直接连接；BOSS/猎聘/智联等返回 `CHANNEL_API_REQUIRED`，等客户企业账号与官方 API/合作。
- 候选人：去重、来源、申请阶段（新申请/初筛/面试/Offer/已入职/已淘汰）。
- 面试会话：仍通过原有 Evidence Core 创建（管理员/招聘官），面试官查看自己参与的场次；观察员需要逐场授权。

### 1.3 管理控制台
- **Platform Console**：`/platform` 平台经营概览、租户用量、租户详情/套餐订阅修改；`/platform/audit` 平台审计。平台管理员只看计数/用量/账单口径，不读候选人内容。
- **Tenant Console**：`/usage` 租户席位数、AI 小时、职位数、套餐、预计年费、近期用量。
- **权限修复**：
  - 面试官不能创建面试（API 403；UI 无新建按钮）。
  - 观察员必须被逐场授权才能看面试；`POST/DELETE /api/sessions/:id/observers`。
  - 租户 admin 不是平台管理员；平台路由 403。
  - 审计页增加动作/实体筛选与 CSV 导出；导出本身写审计。
- **平台管理员**：`platform@interviewos.local`（demo 密码同其他演示账号），`is_platform_admin=1`。

### 1.4 用量与计量
- 表：`plans`、`subscriptions`、`usage_events`；预置 AI Hiring OS 与 Recruiting Suite 套餐。
- AI 小时：按处理音频分钟 / 60，向上取整到 0.1 小时；写入 `usage_events`（幂等键按转录）。
- ASR 分钟、LLM tokens 作为内部用量事件保存；Mock 为 0。
- 额度信号：`/api/usage` 返回套餐、席位、AI 小时、是否近限/超额、预计年费。
- 目前**未实现**：真实按额度扣减/硬停、账单/发票/收款、超额计费、SSO/SCIM。

### 1.5 配置项
- ATS 只读同步：Greenhouse（OAuth2 client credentials）、Ashby（Basic API Key）、Moka（Basic，路径由 Moka CSM 提供）。
- 精确字段见 `.env.example` 与 `docs/CONFIGURATION.md`。无密钥时 `/api/ats` 显示未配置，同步返回 503 + 缺项，不伪造。
- 招聘平台发布：客户企业账号 + 官方 API/合作；当前只支持官网/微信连接，其他平台明确拒绝。

## 2. 测试与评审

- 自动化测试：`node --test test/*.test.js` → **24/24 通过**（原 17 + 新增 7）。
- 角色评审脚本：`node scripts/role-review.mjs` → 24 项检查、0 失败（平台/管理员/招聘官/面试官/观察员/审计员）。
- 浏览器 UI 检查：`node scripts/ui-ai-hiring.mjs`（需 Edge CDP 9222）→ 平台经营、平台租户、平台审计、AI Hiring Desk、职位、租户用量、Hiring Memory、审计页；无控制台错误。
- 截图：`data/screenshots/31`–`38`。

## 3. 明确未完成 / 需后续

| 项 | 状态 | 说明 |
|---|---|---|
| 真实 LLM/ASR 质量验证 | 未完成 | Mock 全流程可跑；真实供应商需密钥、合同、数据条款；OpenAI-compatible/Deepgram 协议契约有测试 |
| Sourcing Agent | 未实现 | 需要授权人才库/ATS 检索、评分与触达；不爬取 |
| Offer Agent / 排期 | 未实现 | P2 |
| ATS 候选人导入 | 未实现 | 当前仅职位只读同步；需 ATS 权限与字段映射 |
| 招聘平台发布 | 未实现 | 官网/微信可连接；BOSS/猎聘/智联需官方合作 |
| 账单/发票/收款 | 未实现 | 当前只展示预计年费 |
| 额度硬停/超额计费 | 未实现 | 预警/标识已就绪 |
| SSO/SCIM/MFA | 未实现 | 需企业 IdP |
| 专用模型/微调 | 未实现 | 当前为 LLM + 规则 Mock；Evidence 引用校验已实现 |
| 私有化/数据驻留 | 未实现 | 仍 SQLite/本地文件 |

## 4. 已知边界

- 平台管理员与租户 admin 当前都是 users.role='admin' + `is_platform_admin` 标记；不是独立平台账号体系。生产建议独立身份域与 MFA。
- 招聘核心的发布/申请主要是自建记录；从真实招聘平台回收申请、简历解析尚未实现。
- `agent_runs` 展示/审批已实现；Agent 的“工具调用”目前是受控的代码路径，不是可配置 tool runtime。
- AI 只用 Mock 时，所有 AI 结果都应视为流程演示，不能作为真实招聘依据。
