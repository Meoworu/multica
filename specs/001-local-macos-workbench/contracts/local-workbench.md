# 本地工作台接口

## 桌面管理

应用公开启动、停止、状态、日志、备份、恢复、升级与卸载操作。原生菜单调用主进程内的本地管理器，由主进程限定当前实例、操作参数和可执行命令。文件位置由用户选择并校验，UI 无任意命令执行权限。

- 启动和停止幂等。停止成功表示已确认当前恢复涉及的本安装服务均已停止。状态具备 `not_ready`、`stopped`、`starting`、`ready`、`maintenance`、`error`，返回组件就绪、环回端点和可读错误码。
- 日志只读取本实例及所选组件的有界输出，生产凭据和业务正文不进入诊断。依赖缺失、端口冲突、版本不支持、磁盘不足、备份无效和维护进行中均有可操作提示。
- 备份返回格式版本和归档路径。恢复预检成功后才进入替换流程；已有实例需要显式确认，发生错误保留恢复前的数据。升级返回当前及目标版本、阶段结果和可恢复版本。冷启动处理未决切换，按持久化决定选择实例并确认另一实例停止。失败时保留两套数据、暂停写入并提示重试。
- 卸载默认保留。删除须单独确认，只清理由当前安装持有的数据，并标明用户另行保存的备份路径。拖走 DMG 内应用时保留持久化数据。
- 更新检查和可选资源下载采用独立开关。关闭更新时不调用官方 feed 或下载器。关闭资源下载时使用随安装组件交付的本地资源。

## 本地身份与模板

管理器按安装实例授权一次性凭据交付，后端使用现有用户与会话体系。首次打开创建空白工作区，后续打开直接进入既有工作区。会话失效由本地版自动恢复，界面保持恢复状态或工作区。真实权限错误沿用现有权限处理。工作区初始化的扩展点约定版本 `1`，输入包括已授权工作区 ID、初始化请求幂等键及可选模板标识。当前交付只接受空白初始化，未配置模板时返回 `skipped` 并进入工作区。未来模板适配器使用相同入口并扩展结果，失败可重试、不得影响已持久化的身份或工作区。

## Implemented version 1 boundary

Native menus invoke the instance manager directly. The sandboxed web window receives no privileged renderer IPC or preload bridge. The manager serializes maintenance and lifecycle changes; file choices and destructive confirmations remain native dialogs.

`initializeBlankWorkspace(manager, cookies, templateId?, preferredWorkspaceSlug?)` uses the private local session, selects an existing accessible workspace or creates the instance's stable blank workspace, and marks onboarding `skip_existing`. It returns `{ version: 1, workspaceId, requestId, status: "skipped", path }`; `requestId` is the installation instance ID. A nonempty template ID is rejected before modification. The current entry creates no runtime and imports no template. Failed/malformed workspace responses stop initialization rather than create a duplicate workspace.

Backups are versioned private directory bundles ending in `.multicabackup`. Restore and upgrade share the same validated staging pipeline. The installer ships no optional update/resource feed; the independent switches are default-off and only an explicit native action can request a publisher-pinned HTTPS source supplied by a future installer.

Automatic session recovery waits for maintenance and refreshes only a ready instance. It cannot start stopped services. Explicit Stop, confirmed removal and quit cancel pending recovery; only an explicit lifecycle action (Start, confirmed restore/upgrade or a new application launch) enables startup again. Stop and shutdown hold the maintenance lock until their lifecycle work settles.

When recovering a session, the current workspace slug is matched against the authenticated workspace list. If it remains accessible, initialization selects it; otherwise it falls back to the existing first-workspace or blank-workspace initialization behavior.
