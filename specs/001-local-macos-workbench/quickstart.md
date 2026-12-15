# 构建与验收指南

下列命令在研发核对并整合[交接版本](plan.md#实现基线与交接)后，从仓库根执行。用专用 Docker 项目和合成数据执行故障注入。

## 构建与启动

1. 在 Apple 芯片 Mac 安装并启动 Docker Desktop。运行 `docker version`、`docker compose version`，确认本机引擎正常。记录 macOS、Docker Desktop、Compose 与镜像平台。
2. 按仓库锁定版本准备 Node、pnpm 和 Go，执行 `pnpm install --frozen-lockfile`。
3. 构建内部测试包，运行 `pnpm --filter @multica/desktop run package:local -- --smoke`。在 `apps/desktop/dist/local/` 核对 DMG、应用、源码清单与许可材料，并记录产物 SHA-256。内部测试使用 ad-hoc 签名。签名完整性可用 `codesign --verify --deep --strict "<已安装应用路径>"` 核对，另记录目标 Mac 在现行安全策略下的安装及启动结果。
4. 将 DMG 内应用拖到「应用程序」，通过 Finder 打开。在干净的目标 Mac 上使用实际最终包验证镜像准备和首启路径。当前实现从安装包加载固定镜像，服务用 Compose 本地启动。应用管理菜单提供启动、停止、状态、诊断和维护。正常打开与会话恢复均应自动进入工作区。

## 自动化验证

- 快速回归使用 `pnpm --filter @multica/desktop test src/main/local-workbench`。覆盖会话恢复、切换记录、错误与重试。API 响应改动补解析和异常响应测试。
- 完整前端检查运行 `pnpm typecheck`、`pnpm lint`、`pnpm test`、`pnpm check:ui-tokens`。后端变更执行 `make test`，并可用 `(cd server && go test ./cmd/local_workbench)` 迭代。若改 SQL，先 `make sqlc` 并按仓库规则运行迁移检查。脚本变更运行 `pnpm test:scripts` 及相应 shell 测试。
- 真 Docker 基线夹具在包资源准备好后执行 `MULTICA_RUN_LOCAL_WORKBENCH_TEST=1 pnpm exec node e2e/local-workbench.runtime.mjs`。跨版本测试通过 `MULTICA_LOCAL_PREVIOUS_RELEASE` 指定旧包清单，确保相应旧镜像已加载。扩展夹具覆盖真正的子进程退出及冷启动。夹具直接建立会话，最终 DMG 的完整免登录路径需单独验证。
- Review Gate 在审查阶段显式执行。核对完整基线、审查 HEAD 与报告目录。保留上轮报告和退出码，另记录本轮报告结果。

## 实机验收和证据

| 标准 | 操作和通过证据 |
| --- | --- |
| SC-01 | 干净 Mac 首启录屏，应用自动进入空白工作区，导航记录无用户可见登录页。重复打开只有一套服务。另测占用端口、Docker 不可用再恢复，记录本机和第二台设备的端口探测及故障提示。 |
| SC-02 | 退出应用并停止服务，断开外网，重开并核对同一工作区 ID。用测试夹具使运行中的会话失效，验证前台保持在自动恢复或工作台界面且身份与工作区 ID 一致。记录任务、评论、附件上传下载、设置四类结果及附件摘要。 |
| SC-03 | 样本包括附件、设置和已有运行记录。备份后重启、跨版本升级、在干净实例恢复，再比较记录 ID、字段、设置值与附件 SHA-256。复验快照后停写及前三轮落盘和重启故障。分别验证保留和明确删除两条卸载路径。 |
| SC-04 | 在联网环境覆盖首装、首次打开、核心操作、异常和后台空闲。对桌面主进程、渲染、前端、后端和容器采集目的地址、触发场景和请求结果。逐项验证官方业务数据传输、遥测、分析及错误上报请求均为零。分别验证两个开关关闭时对应请求为零，区分显式准备镜像的流量。 |
| SC-05 | 无模板配置走完整初始化，检查版本化模板接口可以定位。 |
| SC-06 | 在真实 Docker 上对恢复与升级分别验证候选服务就绪但未提交时异常退出，以及已提交后异常退出。重开后按切换决定核对唯一运行实例及事务数据，并确认另一实例卷保留。使用已知项目名分别运行 `docker ps --filter label=com.docker.compose.project=<项目名>` 检查运行中容器。点「停止服务」后两套运行中容器均为零。再注入停止失败并重试，记录错误提示、停写和恢复写入；重复冷启动验证幂等。 |

本轮为文档修订。干净 Mac、完整断网、跨机隔离、全进程出站、运行中会话恢复和第 4 轮修复验收待后续执行。每份实测证据记录命令退出码、源码提交及安装包校验值。
