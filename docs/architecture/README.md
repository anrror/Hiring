# InterviewOS 架构文档

本目录同时保留两类架构：

1. **生产目标架构（Go + DDD）**：`mesh-service-architecture.md` / `.html` / `.png`
   - Cell-based（单元化）+ Zero-trust Service Mesh + 分层租户隔离 + 异步 AI 工作流。
   - **Go 1.22+ + DDD 分层**（transport → application → domain ← adapters）；内部 gRPC、外部 REST。
   - 面向大规模多租户：故障域隔离、租户 placement、RLS/独立 schema/独立 Cell、租户限流与公平调度、数据驻留、可观测与 DR。
   - 这是目标设计，不是当前代码已实现的内容；仓库 `go/` 已落地最小 DDD 骨架。

2. **当前本地 MVP 参考实现**：`product-architecture.html` / `.png`、`technical-architecture.html` / `.png`
   - 单体 Node 24 + node:sqlite + 原生 SPA，用于验证业务闭环与权限逻辑。
   - 它是迁移起点，不作为多租户生产部署形态。

## 生产目标架构图

![生产目标技术架构：Cell-based Service Mesh](mesh-service-architecture.png)

- 源文件：[mesh-service-architecture.html](mesh-service-architecture.html)
- 设计文档：[mesh-service-architecture.md](mesh-service-architecture.md)

## 旧图说明（单体 MVP）

- `product-architecture.html` / `.png`：产品架构（用户与场景、AI Hiring Team、Hiring Brain、Hiring Core、管理/计费/信任底座）。
- `technical-architecture.html` / `.png`：当前代码结构（客户端、HTTP 服务、领域模块、SQLite/本地存储、外部边界）。
- 当前 MVP 的真实 OIDC 签名/JWKS、独立专用模型训练、支付网关、税控发票、短信/邮件投递、生产数据库/对象存储/数据驻留均未完成；图中已标注。

## 说明

- 目标架构中的 Service Mesh 只解决服务间身份与调用策略；租户数据隔离必须由 JWT/API Key、服务授权、数据库 RLS、独立 schema/独立 Cell 共同保证。
- 不把“共享数据库 + 应用层 filter”或“只看 Mesh”当成多租户隔离。
- 上线前必须通过跨租户负向测试、单租户噪声压测、Cell 故障与 DR 演练。
