# 构建与验收指南

下列命令在仓库根执行。当前阶段验证文档、Spec Kit 集成和上游 Compose 配置的静态展开。本地版打包入口与清单须由研发落地。

## 构建和启动

1. 在干净的 Apple 芯片 Mac 检查 `docker version`、`docker compose version`。确认 Docker 在本机运行。记录实际 macOS、Docker Desktop、Compose、镜像平台版本。
2. 开发机用项目规定的 Node、pnpm 和 Go，执行 `pnpm install --frozen-lockfile`。可用 `make selfhost-build` 验证上游基线，结束用 `make selfhost-stop`。在未运行其他同名自托管栈的隔离环境执行。
3. 上游桌面打包命令为 `pnpm --filter @multica/desktop run package -- --mac --arm64 --publish never`。本地版拟新增 `pnpm --filter @multica/desktop run package:local`，使用独立本地配置和签名目标。镜像构建复用现有 Dockerfile，交付清单固定镜像摘要。
4. 安装包首次启动时由桌面管理器等效执行本地清单的 `docker compose -p <instance> -f <manifest> pull`，仅获取固定镜像。正常启动执行 `docker compose -p <instance> -f <manifest> up -d --pull never --no-build`。管理器以同一清单检查 `ps`、健康端点及日志，停止使用 `stop`。占位符按本地安装生成的值填入。 [Docker Compose 启动选项](https://docs.docker.com/reference/cli/docker/compose/up/)
5. 分发验收记录 `codesign --verify --deep --strict <app>`、`xcrun stapler validate <dmg>`、`spctl --assess --type execute --verbose=2 <app>` 的结果和默认 Gatekeeper 下的启动结果。

## 代码验证

- 前端运行 `pnpm typecheck`、`pnpm lint`、`pnpm test`、`pnpm check:ui-tokens`。
- 后端运行 `make test`。若改 SQL，先 `make sqlc`，并按仓库规则运行迁移相关检查。脚本变更运行 `pnpm test:scripts` 与对应 shell 测试。全链路按需运行 `make check`、`pnpm exec playwright test`。
- 桌面实机通过最终 DMG 验证。为端口冲突、认证并发与重放、配置缺失、失败回退、出站开关保留可重复的回归检查。

## 实机验收和证据

| 标准 | 操作和通过证据 |
| --- | --- |
| SC-01 | 干净 Mac 首装、本地登录、空白工作区、重复启动、占用预设端口、Docker 不可用再恢复。记录本机/第二台设备端口探测结果和诊断截图。 |
| SC-02 | 清理首次运行的浏览器缓存，退出本地账号并停止服务，断开外网。重新启动和登录，创建任务、评论、上传下载附件、修改设置。记录四类结果与附件摘要。 |
| SC-03 | 样本含附件、设置、运行记录。备份后重启、升级并从空实例恢复；比较行 ID 和字段、配置值、附件 SHA-256。注入迁移失败和损坏归档，确认原实例可用。卸载保留后重装，以及明确确认删除后重装，分别核对数据。 |
| SC-04 | 在联网环境，采集首装、首次登录、核心操作、主动触发异常和后台空闲流量。覆盖周期遥测触发点（用定时器测试或覆盖一个发送周期）。分别核对桌面主进程、渲染、Web 与后端容器；使用合成标识和可观测代理/测试端点检查可能出站的请求。提交脱敏的分来源、目的、触发场景和结果记录。开关关闭分别验证零请求。 |
| SC-05 | 无模板配置走完整初始化；验证模板扩展契约可定位，并核对归档和版本清单。 |

Review Gate 由代码审查阶段显式执行。该扩展 v1.1.0 的收集辅助脚本依据 Git 分支或最近修改的规格目录定位报告。审查前对照交接信息核验 `feature_dir`、`merge_base` 与 `HEAD`，明确使用方案交接提交为实现差异基线，将报告写入本规格目录。
