# 源码差距与技术选型

静态核查基于上游 `02ca98ad7d42814f01e632afb1bc457109caf689`（0.15.1）。规划工作树起点为内容相同的 `2583a39e8ca531d2b2213ca5c8ae0b1f5be6dfe7`。安装包、镜像运行、离线功能和数据维护待实机验证。

## 源码差距

| 主题 | 当前源码证据 | 需要补齐 |
| --- | --- | --- |
| 自托管 | `docker-compose.selfhost.yml` 已组合前端、后端、pgvector/PostgreSQL 17，环回发布 Web/API 端口，数据库无宿主端口，现有标签可变。`docker-compose.selfhost.build.yml` 构建当前源码。 | 固定摘要和配置，隔离 Compose 项目和卷，验证 Docker Desktop 的端口与出站行为。 |
| 桌面 | `apps/desktop/electron-builder.yml` 已定义 DMG；`apps/desktop/scripts/package.mjs` 现有构建打包 CLI 与语音资源。`apps/desktop/src/main/runtime-config-loader.ts` 读取用户目录配置，缺失使用 `shared/runtime-config.ts` 中的官方地址。 | 为本地构建使用独立应用身份、配置和更新通道，复用配置解析与构建能力。去掉本地版不需要的执行环境准备和语音下载路径。 |
| 身份 | `server/internal/handler/auth.go` 提供发码、验码、会话和用户创建。`server/internal/service/email.go` 无邮件服务时将验证码打印到 stdout。 | 为本地版提供私有一次性凭据交付，限定本地身份，保留会话行为；避免固定验证码、邮件发送和日志泄漏。 |
| 离线资源 | `Dockerfile.web` 复制 Next.js standalone、静态文件和 public 文件。`apps/web/next.config.ts` 配置环境与代理。 | 核对构建时注入的 URL 与首启资源请求。将核心字体、图标与客户端初始化所需资源随包交付，测试空缓存。 |
| 出站 | `SELF_HOSTING.md` 记录 `DO_NOT_TRACK`；`server/internal/analytics/client.go` 和 `server/internal/handler/config.go` 读取 `ANALYTICS_DISABLED`，上游 Compose 缺少这一透传。`packages/core/analytics/index.ts` 可发送异常捕获。`apps/desktop/src/main/updater.ts` 自动下载。`server/internal/themestore/store.go` 可访问主题仓库。 | 分别关闭遥测、分析和错误上报，控制更新和资源下载。盘点主题、头像、字体、集成、导航与后台请求，联测进程和容器。 |
| 数据与运维 | Compose 分开保存 `pgdata` 和 `backend_uploads`，脚本 `scripts/selfhost-wait.sh` 与健康端点可复用。 | 补齐实例生命周期、数据库和附件一致快照、配置与密钥保全、升级回退及保留或删除卸载。 |

## 安装方案比较

| 方案 | 用户依赖与安装体验 | 维护成本 |
| --- | --- | --- |
| 安装包管理 Docker Compose（采用） | 需预装并运行本机 Docker，具备 Compose。首装拉取固定镜像，后续使用本机缓存。应用提供服务管理入口。 | 复用上游容器构建、卷和健康检查。主要管理版本、镜像交付、隔离配置、备份与迁移。 |
| DMG 内置后端与数据库 | 无需预装 Docker。随包提供 Go 后端、带扩展的 PostgreSQL、Next.js 前端和 Node 运行时。 | 按 Mac 架构维护运行组件、签名/公证、进程管理、数据库初始化和升级。 |

Docker Compose 符合需求摘要中降低打包和升级维护成本的选择。首版拟仅验收 Apple 芯片，固定 Docker Desktop/Compose、系统版本和镜像平台以实机结果为准。组织自行准备 Docker，分发方按实际环境核对 Docker Desktop 条款。 [Mac 安装文档](https://docs.docker.com/desktop/setup/install/mac-install) · [Docker Desktop 许可](https://docs.docker.com/subscription-billing/desktop-license)

## 分发和发布证据

根目录 `LICENSE` Part I §§1、3 规定内部使用范围、品牌保留和完整许可证交付。`NOTICE` 提供归属声明。`packages/ee/LICENSE` 和 `server/ee/LICENSE` 单列 EE 条款。交付前对实际 DMG 和镜像组件列清单，核对完整许可证、变更声明、品牌和第三方归属。保留产品品牌，使用独立 bundle identifier 隔离安装。组织分发建议使用 Developer ID 签名及公证，在默认 Gatekeeper 策略的干净机器验证 DMG。证书和分发凭据待发布负责人落实。 [Apple 公证文档](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution)
