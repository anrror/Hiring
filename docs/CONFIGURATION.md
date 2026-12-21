# InterviewOS 外部服务与配置清单

> 目标：把已经能跑的部分跑起来；把尚未接入的服务，按真实接口留出准确配置项，不伪造“已接通”。

## 1. 配置优先级与文件

- 默认读取项目根目录 `.env`；系统环境变量优先于 `.env`。
- 参考 [`../.env.example`](../.env.example)；**不要提交真实 `.env`、密钥、候选人音频或 DPA 受限数据**。
- 生产环境建议用平台 Secret Manager 注入，不使用文件。
- `PUBLIC_BASE_URL` 必须改成候选人可访问的 HTTPS 域名，否则候选人同意链接不可用。
- 生产环境必须：`NODE_ENV=production`、`ENABLE_DEMO_ENDPOINTS=false`、`SECURE_COOKIES=true`。

## 2. 已实现 / 未实现的边界

| 能力 | 当前状态 | 说明 |
|---|---|---|
| 本地账号、租户、角色 | 已实现 | 租户 admin / recruiter / interviewer / observer / auditor；平台管理员 `is_platform_admin`；MFA（TOTP）已实现；SSO/SCIM 仅配置意图，无真实 OIDC 登录 |
| AI Hiring OS 基础 | 已实现 | AI Hiring Desk、Job Intake、Review/Candidate Brief、Screening、Sourcing（仅租户人才库）、Copilot、Hiring Memory；Mock 可全流程跑通，真实 LLM 需密钥 |
| 招聘核心 | 已实现 | 职位/审批/发布、渠道状态、候选人申请/阶段、面试安排提案、Offer 审批流、面试证据；招聘平台连接需客户账号/官方 API |
| 计费 | 已实现 | 月摊套餐 + AI 小时超额、发票生成、标记收款、平台收入汇总；**无支付网关、无真实税/发票系统** |
| 额度执行 | 已实现 | soft/hard 模式；hard 模式下 AI 操作返回 402；仅 admin 可改设置 |
| API Key | 已实现 | `ios_...` Bearer；租户范围、scope 校验、服务端仅存哈希、可撤销；仅开放 jobs/applications/offers/audit 只读或写入 |
| 候选人同意链接、分目的同意、拒绝、撤回 | 已实现 | 撤回会删除音频、转录、AI 评分卡 |
| 音频上传（视频/现场） | 已实现 | 本地磁盘；<=200MB（可配）；不含电话桥 |
| 真 ASR | 部分实现 | OpenAI-compatible、Deepgram 适配器；**无密钥不能验证**；Tencent 仅配置预留 |
| AI 评分草稿 | 部分实现 | OpenAI-compatible 适配器 + Mock 规则；需密钥验证 |
| 证据锚定与人工复核 | 已实现 | 引文必须逐字来自转录；人工评分必须勾选确认才能提交 |
| CSV/JSON 导出 | 已实现 | 服务端导出；**PDF 目前使用浏览器打印/另存** |
| 审计日志 | 已实现 | 只追加；SQLite 触发器禁止 update/delete |
| 设备（录音笔/眼镜） | 未实现 | V1.0 仅上传/演示；设备 SDK 留到后续阶段 |
| 电话桥 | 未实现 | V1.0 创建面试时拒绝 `phone`；V1.1 单独验证 |
| 邮件/短信邀请 | 未实现 | 当前复制链接；不发送邮件 |
| SSO/SCIM | 未实现（仅配置意图） | `/api/sso` 保存 provider/issuer/client_id；未配置 secret 时显示未配置；不提供真实 OIDC 登录/SCIM 同步 |
| ATS / 日历 | 部分实现 | ATS 职位只读同步 + 候选人导入适配器（Greenhouse / Ashby / Moka，精确配置项）；无密钥不能验证；日历未实现 |
| 渠道发布 | 部分实现 | 官网/微信可连接；BOSS/猎聘/智联等需要客户企业账号与官方 API/合作，不会伪造连接 |
| 服务端 PDF | 未实现 | 浏览器打印可用；CSV/JSON 已可用 |
| 数据保留 | 部分实现 | `npm run retention` 清理音频与过期会话；审计不自动删除 |
| 合规（DPIA/等保/生成式 AI） | 未完成 | 需法务/安全评估，不是代码能替代 |

## 3. 已实现的供应商配置

### 3.1 Mock（本地默认，不能用于真实数据）

```dotenv
ASR_PROVIDER=mock
LLM_PROVIDER=mock
ENABLE_DEMO_ENDPOINTS=true
```

- Mock ASR 返回 [`fixtures/demo-interview.json`](../fixtures/demo-interview.json) 的固定转录，并明确标注 `mock:fixture`。
- Mock LLM 使用关键词规则生成带证据的评分草稿，不调用外部模型。
- UI 会持续显示“Mock 外部服务”警示；**不得把 Mock 转录或 Mock 评分当作真实识别/评估结果**。

### 3.2 OpenAI-compatible ASR

适用于提供 `/audio/transcriptions` 的兼容网关/模型服务；接口为 `POST {ASR_BASE_URL}/audio/transcriptions`，使用 `Authorization: Bearer {ASR_API_KEY}`，multipart 上传文件。

```dotenv
ASR_PROVIDER=openai
ASR_BASE_URL=https://api.openai.com/v1
ASR_API_KEY=sk-...
ASR_MODEL=whisper-1
ASR_LANGUAGE=zh
```

注意：

- `ASR_BASE_URL` 通常要带 `/v1`，最终路径是 `${ASR_BASE_URL}/audio/transcriptions`。
- 适配器发送 `response_format=json`；若供应商需要 `verbose_json`、不同模型名或不同端点，需要改 `src/providers.js`。
- 如果网关不支持 `response_format`，请先确认其接口；当前适配器会按错误返回，不会静默降级到 Mock。
- 单文件上传适合录好的整场面试；**实时流式 ASR 不在 V1.0**。

### 3.3 Deepgram

官方预录音接口为 `POST https://api.deepgram.com/v1/listen`，认证头 `Authorization: Token {DEEPGRAM_API_KEY}`。适配器使用 `diarize=true`、`utterances=true`、`smart_format=true`、`punctuate=true`。

```dotenv
ASR_PROVIDER=deepgram
DEEPGRAM_API_KEY=...
DEEPGRAM_MODEL=nova-3
DEEPGRAM_LANGUAGE=zh-CN
DEEPGRAM_ENDPOINT=https://api.deepgram.com
```

注意：

- `zh-CN` 是否需要改成 `zh` / `multi`，以 Deepgram 当前模型支持为准；Nova-3 支持中文普通话，但不同模型/套餐的语种代码可能不同。
- 适配器读取 `results.utterances`；若没有 utterances，退化为一整段 `unknown`，不会伪造说话人。
- 参考：[Deepgram Models & Languages](https://developers.deepgram.com/docs/models-languages-overview)、[Nova-3 language prompting](https://developers.deepgram.com/docs/nova-3-language-prompting)。

### 3.4 OpenAI-compatible LLM

调用 `POST {LLM_BASE_URL}/chat/completions`；使用 `Authorization: Bearer {LLM_API_KEY}`。适配器要求模型返回 JSON，并对证据做逐字校验；**不接受工具调用，不输出 hire/no_hire**。

```dotenv
LLM_PROVIDER=openai
LLM_BASE_URL=https://api.deepseek.com/v1
LLM_API_KEY=...
LLM_MODEL=deepseek-chat
LLM_TEMPERATURE=0.2
```

兼容示例：

- DeepSeek：`https://api.deepseek.com/v1`
- 通义千问兼容模式：`https://dashscope.aliyuncs.com/compatible-mode/v1`
- OpenAI：`https://api.openai.com/v1`

注意：

- `LLM_BASE_URL` 要指向包含 `/chat/completions` 的基础路径；多数网关需要以 `/v1` 结尾。
- 适配器会先尝试 `response_format={"type":"json_object"}`；部分网关不支持时自动重试一次不带该参数。
- 提示词明确要求“只把候选人自己的陈述作为能力证据”和“引文逐字复制”；代码仍会在保存前校验 `quote` 是否为原文连续子串。
- **没有真实 API Key 的情况下，不能声称已验证真实 ASR/LLM 效果**；当前自动化测试覆盖 Mock 全流程，以及 OpenAI-compatible/Deepgram 的本地假服务协议契约，但不覆盖真实供应商的识别质量、密钥权限、限流/超时与数据条款。

## 3.5 ATS 只读同步配置（部分实现，需客户账号）

接口：`GET /api/ats` 查看缺什么；`POST /api/ats/{greenhouse|ashby|moka}/sync` 同步职位到 InterviewOS 的职位草稿。没有凭据会返回 503 和明确缺项，**不会伪造连接**。

```dotenv
# Greenhouse Harvest v3：OAuth2 client credentials
# POST {GREENHOUSE_AUTH_URL}/token，Basic(clientId:clientSecret)，grant_type=client_credentials&sub=userId
# GET {GREENHOUSE_BASE_URL}/v3/jobs，Bearer token；用户需 Site Admin 权限
GREENHOUSE_BASE_URL=https://harvest.greenhouse.io
GREENHOUSE_AUTH_URL=https://auth.greenhouse.io
GREENHOUSE_CLIENT_ID=
GREENHOUSE_CLIENT_SECRET=
GREENHOUSE_USER_ID=

# Ashby：HTTP Basic（API Key 作为 username，密码为空）；POST {ASHBY_BASE_URL}/job.list
ASHBY_BASE_URL=https://api.ashbyhq.com
ASHBY_API_KEY=

# Moka：HTTP Basic（API Key 作为 username）；Base URL/路径由 Moka CSM 提供，不能猜
MOKA_BASE_URL=
MOKA_API_KEY=
MOKA_JOBS_PATH=
```

- 参考：[Greenhouse Harvest 认证](https://harvestdocs.greenhouse.io/docs/authentication)、[Ashby 认证](https://developers.ashbyhq.com/docs/authentication)、[Moka API 文档](https://www.mokahr.com/docs/api/english.index.html)。
- 当前同步只创建职位草稿，不导入候选人/面试；候选人导入需要后续按 ATS 权限与字段映射单独实现。
- 若客户不允许应用凭据访问，可先用 CSV 导入；不要把 API Key 放在浏览器侧。

## 3.6 模型路由与专用模型配置（部分实现）

- `LLM_MODEL_ORCHESTRATOR`、`LLM_MODEL_EVIDENCE`、`LLM_MODEL_AGENTS` 可分别指定 OpenAI-compatible 的 model id；未设置则回退 `LLM_MODEL`。
- `LLM_MAX_TOKENS` 可选；默认不发送。
- Agent 模型路由：Job Intake → orchestrator；Candidate Brief → evidence；Screening/Sourcing → agents；模型 token 写入内部用量；Agent 调用受 AI 小时额度检查。
- 专用模型（ASR/Evidence/Rubric/审核）当前是**规则/适配层**：ASR 可接 OpenAI-compatible/Deepgram；Evidence 与 Rubric 评分由同一 LLM 或 Mock 规则完成，未训练/部署独立模型。
- 没有真实模型/Key 时，所有 Agent 结果仍是 Mock，不能作为真实招聘依据。
- 参考模型服务配置示例仍见上一节；真实模型选择需按质量/成本/数据条款自行验证。

## 4. 配置预留：尚未接入

### 4.1 腾讯云 ASR（未实现，配置预留）

- 服务端点：`asr.tencentcloudapi.com`
- API 版本：`2019-06-14`
- 一句话识别：`Action=SentenceRecognition`；限制 **≤60 秒、≤3MB**，测试/短片段可用，不适合整场面试。
- 录音文件识别：`Action=CreateRecTask`；适合长音频，异步回调/轮询；支持 `EngineModelType`、`ChannelNum`、`SpeakerDiarization`、`SpeakerNumber`、`CallbackUrl` 等。16k 音频只支持单声道；8k 电话双声道可物理分轨。
- 鉴权：腾讯云 API 3.0 签名，使用 CAM 的 `SecretId` / `SecretKey`；`SentenceRecognition` 不需要 `Region`，`CreateRecTask` 的 Region 为可选。
- 参考：[一句话识别](https://cloud.tencent.com/document/product/1093/35646)、[录音文件识别请求](https://cloud.tencent.com/document/product/1093/37823)、[API Explorer](https://console.cloud.tencent.com/api/explorer?Product=asr&Version=2019-06-14&Action=SentenceRecognition)。

```dotenv
# 预留；当前 ASR_PROVIDER=tencent 会返回 503，不会伪造调用成功
TENCENT_ASR_SECRET_ID=
TENCENT_ASR_SECRET_KEY=
TENCENT_ASR_REGION=
TENCENT_ASR_ENGINE=16k_zh
TENCENT_ASR_MODE=recording_file
```

实现建议（下一阶段）：

1. 先实现 `CreateRecTask` + 回调/轮询，使用 COS 预签名 URL 提交长音频；
2. 使用双声道电话音频时优先 `ChannelNum=2`，不要同时依赖 `SpeakerDiarization`；
3. 将腾讯返回的 `ResultDetail` 映射到本项目的 `segments`，保留 `speakerId` → 说话人映射；
4. 不要将 `SecretId/SecretKey` 下发到浏览器；网关只调用后端。

### 4.2 Plaud Embedded（设备采集，未实现，配置预留）

- 官方流程：Partner Token（`client_id` + `secret_key`）→ User Token → Embedded SDK 绑定/同步设备 → Transcription API 异步转写。
- Partner Token：`POST https://{region.domain}/developer/api/oauth/partner/access-token`，Basic `base64(client_id:secret_key)`。
- User Token：`POST /open/partner/users/access-token`（用 Partner Token）。
- SDK 初始化参数：`userAccessToken` 与 `customDomain`（例如 `platform-us.plaud.ai`，不带 `https://`）。
- 转写任务：`GET /open/partner/ai/transcriptions/{id}`，配合 `X-Client-Id`、`X-Client-Api-Key`；官方文档说明当前 Transcription API 需和 Embedded SDK 配合使用。
- 参考：[Plaud Embedded 端到端流程](https://docs.plaud.ai/plaud-embedded/how-plaud-embedded-works)、[平台概览](https://docs.plaud.ai/overview)。

```dotenv
# 预留；当前代码不会自动绑定设备
PLAUD_CLIENT_ID=
PLAUD_CLIENT_API_KEY=
PLAUD_REGION_DOMAIN=
```

实现建议：V1.1 先做“手机/桌面伴侣 App 同步录音笔文件 → 上传本系统”，不要把 Embedded SDK 直接塞进浏览器；浏览器端不具备可靠的 BLE 后台采集能力。

### 4.3 电话桥（未实现，配置预留）

- V1.0 不接电话；`POST /api/sessions` 的 `mode=phone` 会被 400 拒绝。
- 参考协议：Twilio Media Streams（`wss` 媒体流）与 SIPREC（SIP 录制）。中国落地应优先评估国内 CPaaS/虚拟号/SIPREC 供应商，而不是默认 Twilio。
- 参考：[Twilio Media Streams](https://www.twilio.com/docs/voice/media-streams)、[Twilio SIPREC](https://www.twilio.com/docs/voice/twiml/siprec)。
- 需要同时解决：双方同意（录音前 IVR/网页链接）、虚拟号/主叫显示、双方分轨、通话质量、号码合规、录制文件存储与删除。

```dotenv
# 预留；当前没有电话媒体接入
TELEPHONY_PROVIDER=
TWILIO_ACCOUNT_SID=
TWILIO_API_KEY=
TWILIO_API_SECRET=
TWILIO_MEDIA_STREAM_URL=
```

### 4.4 智能眼镜（未实现，配置预留）

- V1.0 不支持眼镜；V1.1/V1.2 再评估。
- Even Realities G2 官方文档显示：双 micro-LED、四麦克风、无摄像头/无扬声器；代码运行在手机，眼镜作为显示/输入；适合 Glance，不替代采集。
- 参考：[Even Realities developer overview](https://hub.evenrealities.com/docs/get-started/overview)。
- 需要额外配置（厂商侧提供后再填）：App/Client 身份、设备能力声明、BLE 通道、固件/安全更新条款、DPA/企业条款。**不要从浏览器直接承诺 BLE 后台采集**。

### 4.5 其他未实现

| 缺项 | 当前替代 | 后续建议 |
|---|---|---|
| 邮件/短信邀请 | 复制候选人链接 | 接企业邮件/短信供应商；保留“未送达/已查看”审计 |
| PDF 导出 | 浏览器打印/另存 PDF | 服务端模板渲染（需中文字体授权） |
| SSO/SCIM | 本地账号 | OIDC 先行；SCIM 后置 |
| ATS/日历 | 手动创建、CSV/JSON 导出 | 先做 1 家 ATS 深集成，不要一次铺开 |
| 设备管理 | 无 | 设备注册/解绑/远程擦除；Plaud 或自研方案 |
| 数据驻留/BYOK | 单机 SQLite/本地文件 | 生产需 Postgres/对象存储/密钥管理/区域部署 |

## 5. 运行与运维

```powershell
cd interviewos
Copy-Item .env.example .env
# 按需填写 .env；不填则使用 Mock，不要用于真实数据
npm test
npm start
```

- 默认地址：`http://127.0.0.1:3000`。
- 数据目录：`DATA_DIR`（默认 `./data`）；SQLite、上传音频、截图都在这里。
- 演示数据：`npm run seed` 创建一个 Mock 证据闭环会话（会写入当前 DB）。
- 保留清理：`npm run retention`（删除过期音频；清理过期会话；审计仅追加、不自动删除）。
- 重置本地数据：停止服务后删除 `data/interviewos.db` 与 `data/uploads/`（**会丢失全部本地数据**）。

## 6. 责任边界

本文件只描述当前代码与配置。外部供应商的当前接口、价格、地区可用性、企业数据条款与合规适用性，需在采购/签约前由供应商合同与法务/安全确认；本文件不构成法律意见或供应商背书。
