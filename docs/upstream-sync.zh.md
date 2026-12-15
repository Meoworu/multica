# 本地版同步官方源码指南

适用于维护 Multica Local 的开发者。源码合并、安装包构建和已有用户的数据升级分别验收。Git 能自动合并只说明文本没有冲突。

## 1. 选定版本，预演合并

`origin` 指向自有仓库，`upstream` 指向 [官方仓库](https://github.com/multica-ai/multica)。日常升级优先选择[正式发布的版本](https://github.com/multica-ai/multica/releases)，用官方 `main` 提前评估变化。首次配置时先运行 `git remote -v`，仅在缺少 `upstream` 时执行以下命令。

```sh
git remote add upstream https://github.com/multica-ai/multica.git
```

在仓库根目录执行。将示例中的标签替换为实际选定的正式版本，核对远端地址和目标提交。若工作树有改动，先保留改动，换干净工作树操作。

```sh
git status --short --branch
git fetch origin main
version=vX.Y.Z
git fetch --no-tags upstream "refs/tags/$version"
target=$(git rev-parse --verify 'FETCH_HEAD^{commit}')
base=$(git merge-base origin/main "$target")
git show -s --oneline "$target"
git diff --stat "$base" "$target"
git merge-tree --write-tree --name-only origin/main "$target"
```

逐条检查命令结果。拉取失败时停止，避免误用旧的 `FETCH_HEAD`。记录自有仓库基线、官方标签和目标提交。预演出现冲突时，在升级分支中逐项解决。

## 2. 在独立分支合并

```sh
git switch -c "sync/upstream-$version" origin/main
git merge --no-ff --no-commit "$target"
```

逐项检查下表。不要整批选择任一方的文件。解决冲突后逐个暂存文件，用 `git diff --cached --check` 和 `git diff --cached --stat` 核对，再执行 `git commit`。放弃尚未提交的合并可执行 `git merge --abort`。

| 范围 | 检查重点 |
| --- | --- |
| 本地身份与工作区 | 检查服务端认证、Web Provider、共享认证状态和账号菜单。首次自动创建本地所有者，重启复用用户和上次有权访问的工作区。普通版仍可退出登录。 |
| 桌面端与容器 | 检查 `apps/desktop/src/main/local-workbench/`、两个 Dockerfile 和 `deploy/local/compose.yml`。核对启动命令、健康检查、存储路径、端口和离线限制。 |
| 数据库 | 检查 `server/migrations/` 的新增迁移、编号和扩展。当前恢复逻辑拒绝 PostgreSQL 主版本不同或迁移版本高于目标的备份。遇到这些情况先设计并验证迁移路径。 |
| 打包与版本 | 检查 `apps/desktop/scripts/package-local.mjs` 的固定基线、提交计数、镜像和版本清单。合并官方历史也会增加本地版本号，核对产物与实际源码提交。 |

## 3. 验证并记录结果

按 [AGENTS.md](../AGENTS.md) 执行受影响范围的检查。涉及迁移时，合并前刷新 `origin/main`，执行 `node scripts/check-migration-numbers.mjs --head HEAD`。若基线已变化，重新评估并验证合并结果。

在干净的已提交源码上构建内部测试包。以下命令适用于 Apple 芯片 Mac，构建机需要已获准的本地 ARM64 Docker 引擎和 Compose。目标设备无需 Docker Desktop 或 Homebrew。更新 local-runtime.lock.json 时核验官方来源、摘要、配套客体程序、许可证和系统下限。预检下载约 332 MB 的虚拟机镜像，首次运行预检还需要下载 PostgreSQL 镜像。旧版 release.json 与 images.tar.gz 必须来自同一个实际发布包并在同一目录。

```sh
mkdir -p .multica
node apps/desktop/scripts/bundle-local-runtime.mjs --preflight
MULTICA_RUN_LOCAL_WORKBENCH_TEST=1 node e2e/local-workbench.runtime.mjs --preflight
pnpm --filter @multica/desktop package:local --smoke
MULTICA_RUN_LOCAL_WORKBENCH_TEST=1 \
MULTICA_LOCAL_PREVIOUS_RELEASE=/absolute/path/to/previous/release.json \
node e2e/local-workbench.runtime.mjs
```

从 DMG 复制应用后验证嵌套签名和 Lima 虚拟化权限，在无开发工具的设备验证首次联网和后续断网冷启动。设备策略阻止临时签名时联系管理员。

省略旧版清单时脚本默认用同一版本执行升级流程，只能证明同版本流程可用。使用隔离实例和合成数据，保留旧安装包及独立备份。不要用唯一一份真实数据试升级。

- [ ] 自动化检查和增量审查通过，记录冲突处理及剩余风险。
- [ ] 从上一发布版升级，核对任务、评论、附件校验值、工作区设置与运行记录。验证损坏备份、升级中断和回滚后仍能写入。
- [ ] 在安装包中验证首次启动、断网重启、会话失效、原生菜单备份恢复、停止服务和退出。确认无意外外联，其他机器无法访问本机服务。
- [ ] 在合并请求中记录新旧提交、镜像版本、DMG 校验值、测试结果及未验证项。未完成的发布验收单独列出，临时签名包仅供内部测试。

## 4. 合入与回退

审查通过后以保留官方提交历史的方式合入自有 `main`，便于下次识别共同基线。若最终提交改变，按最终提交重新打包并核对版本清单。正式分发前验证 Developer ID 签名、公证和干净机器安装。

升级失败时先停止写入，保留故障实例和备份。优先确认应用已恢复原实例，再核对数据和写入能力。若新版已产生新数据，先保留并核对新增记录，再决定如何回迁。回退 Git 提交不会回退数据库，不能直接让旧程序接管已迁移的数据目录。
