# Multica Local 的 macOS 发版检查

适用于 Apple 芯片 Mac。从仓库根目录执行，使用干净、已提交的源码和本地 Docker。成员首次需要手动安装支持更新检查的版本。

## 准备安装包

- 本地冒烟使用 `pnpm --filter @multica/desktop package:local --smoke`。该包使用临时签名，跳过公证，禁止分发。
- 正式包使用 `pnpm --filter @multica/desktop package:local`。配置 Developer ID Application 和公证凭据。确认构建成功，代码签名、DMG 校验、挂载内容检查、stapler 和 Gatekeeper 全部通过。任一项失败即停止发布。
- 查看 `apps/desktop/dist/local/`。核对应用 Status 显示的版本、随包 `Resources/local/release.json` 与 DMG 文件名一致。在隔离账户验证首次安装、离线启动、备份与恢复。发布前检查随包配置、日志、说明和授权材料是否适合公开分发。

## 人工核对版本和发布

`apps/desktop/scripts/package-local.mjs` 用桌面包版本和固定上游至 HEAD 的提交数构造版本。不同分支可能产生相同构建号。构建脚本不会向 GitHub 发布，也不检查远端是否重名。

1. 在 [Meoworu/multica 的发布记录](https://github.com/Meoworu/multica/releases) 中核对所有本地正式版，按主版、次版、补丁、构建号逐段比较数字。新版本必须高于已有最高版本。首次发布没有历史版本时跳过此项。另查 [标签列表](https://github.com/Meoworu/multica/tags)，目标标签已存在时停止，禁止移动标签或覆盖附件。冲突时从递增版本的源码重新构建。
2. 在打包的提交上创建正式 Release。以 `0.16.0-local.124` 为例，标签为 `local-v0.16.0-local.124`，填写更新说明并上传唯一对应的 `multica-local-0.16.0-local.124-mac-arm64.dmg`。确认附件上传完成，发布时取消预发布标记。无需维护额外版本文件。

## 发布后验证

确认未登录时可访问发布及附件。首版手动安装后检查菜单与联网偏好。下一版发布后，从上一版检查，核对摘要及浏览器下载目标。待任务结束后覆盖安装，核对工作区、任务和设置，按提示备份并升级服务。如需恢复，使用 **Restore Backup…** 选择兼容备份。若发现问题，通知成员暂停安装，修复后发布更高版本。
