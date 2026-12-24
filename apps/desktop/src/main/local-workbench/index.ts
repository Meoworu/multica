import { MetricsScheduler } from "./task-metrics-scheduler";
import { startupURL, renderStatus, startupFailure, startupStatus } from "./startup-page";
import { ipcMain, app, net, Notification, BrowserWindow, dialog, Menu, session, shell } from "electron";
import { fileURLToPath } from "node:url";
import { localRequest } from "./request";
import { z } from "zod";
import { ResourceIPC } from "./resource-ipc";
import { bindLocalIPC } from "./local-ipc";
import { DaemonSupervisor } from "./daemon-supervisor";
import { validateLocalDirectory } from "../local-directory";
import { basename, dirname, join, sep } from "node:path";
import { mkdir, readFile, realpath } from "node:fs/promises";
import { setTimeout as wait } from "node:timers/promises";
import { serviceSnapshot, supports, newInstance, parseRelease, loadInstance, type LocalRelease } from "./config";
import { Bootstrap } from "./bootstrap";
import { ChallengeUnavailable, LocalManager } from "./manager";
import { backup } from "./backup";
import { restore, stopPendingImport } from "./restore";
import { exists, privateDir } from "./installation";
import { upgrade } from "./upgrade";
import { initializeBlankWorkspace } from "./initialize";
import { removeInstallation } from "./uninstall";
import { materialURL } from "@multica/core/issues/material-url";
import { openExternalSafely } from "../external-url";
import { checkReleases } from "./local-releases";
import { LocalUpdates } from "./local-updates";
import { readUpdateState, saveUpdateState, onlinePreferences, saveOnlinePreferences, checkPublisherSource, offlineDefaults } from "./online";

app.setName("Multica Local");
app.commandLine.appendSwitch("disable-background-networking");
app.commandLine.appendSwitch("dns-prefetch-disable");
app.commandLine.appendSwitch("disable-component-update");
app.setPath("userData", join(app.getPath("appData"), "Multica Local"));
if (!app.requestSingleInstanceLock()) app.exit(0);

let window: BrowserWindow | undefined;
let manager: LocalManager | undefined;
let daemon: DaemonSupervisor | undefined;
const authCookieNames = ["multica_auth", "multica_csrf", "multica_csrf_session"];
let metrics: MetricsScheduler | undefined;
let localCookies: string[] = [];
let resourceIPC: ResourceIPC | undefined;
let workspaceId = "";
let workspacePath = "";
class StopCancelled extends Error {}
async function pauseDaemon(shutdown = false) {
  resourceIPC?.reset();
  if (daemon && !await daemon.stop(shutdown)) throw new StopCancelled();
}
async function decideTasks(tasks: Record<string, string>) {
  const { response } = await dialog.showMessageBox({
    type: "warning", message: "Local tasks are still running",
    detail: Object.entries(tasks).map(([id, state]) => id + " · " + state).join("\n"),
    buttons: ["Wait for completion", exiting ? "Cancel tasks and quit" : "Cancel tasks and continue", "Return to workspace"],
    defaultId: 2, cancelId: 2,
  });
  return response === 0 ? "wait" as const : response === 1 ? "cancel" as const : "return" as const;
}
let manualRecovery: Promise<unknown> | undefined;
function localAction(name: string, value: unknown) {
  if (name !== "rescan") return runLocalAction(name, value);
  return manualRecovery ??= runLocalAction(name, value).finally(() => { manualRecovery = undefined; });
}

async function runLocalAction(name: string, value: unknown) {
  const current = manager;
  if (name === "status" && current && !supports(current.instance.release,release,"daemonProtocol"))
    return { state: compatibleBundle(current) ? "upgrade_required" : "app_update_required", tools: [] };
  if (!current || !daemon || !servicesRequested || exiting || stopping || removing || current.state !== "ready") return;
  if (name === "resourceSubscription") {
    if (supports(current.instance.release,release,"resourceProtocol")) return resourceIPC?.invoke(value);
    return;
  }
  if (!supports(current.instance.release,release,"daemonProtocol")) return;
  if (name === "status") return daemon.status;
  if (name === "recheck") return daemon.recheck();
  const grants = daemon.grants;
  if (name === "pick" && grants && window) {
    const pick = await dialog.showOpenDialog(window, { properties: ["openDirectory", "createDirectory"] });
    if (pick.canceled || !pick.filePaths[0] || grants !== daemon.grants) return { ok:false, reason:"cancelled" };
    const path = await grants.select(pick.filePaths[0]);
    const base = await realpath(app.getPath("userData"));
    if (path === base || path.startsWith(base + sep)) {
      grants.cancel();
      return {ok:false,reason:"error"};
    }
    return {ok:true,path,basename:basename(path)};
  }
  if (name === "validate" && typeof value === "string" && await grants?.selected(value)) return validateLocalDirectory(value);
  if (name === "confirm") return daemon.confirm(value);
  if (name === "cancel") return grants?.cancel();
  if (name === "revoke" && typeof value === "string") { await grants?.revoke(value); void daemon.recheck(); return; }
  const rescan = name === "rescan";
  if (rescan || (name === "workspace" && typeof value === "string" && /^[a-f0-9-]{36}$/.test(value))) {
    const url = window?.webContents.getURL();
    const supervisor = daemon;
    await current.exclusive(async () => {
      if (!url || window?.webContents.getURL() !== url || current.state !== "ready" || !servicesRequested) return;
      const path = new URL(url).pathname;
      const slug = path.split("/")[1];
      if (!rescan && workspaceId === value && supervisor.status.workspaceId === value &&
          workspacePath.split("/")[1] === slug) return;
      try {
        const response = await localRequest(current.apiURL + "/api/workspaces", {
          headers: { Cookie: localCookies.map(c => c.split(";")[0]).join("; ") },
        });
        if (!response.ok) throw new Error("Cannot verify workspace");
        const visible = z.array(z.object({ id: z.string().uuid(), slug: z.string() })).parse(await response.json());
        const target = visible.find(w => w.slug === slug && (rescan || w.id === value));
        if (!target) throw new Error("Workspace unavailable");
        if (window?.webContents.getURL() !== url || !servicesRequested) return;
        if (rescan && supervisor.status.workspaceId === target.id) {
          await supervisor.rescan(target.id);
        } else {
          await supervisor.connect(current, localCookies, target.id);
        }
        if (workspaceId !== target.id) metrics?.workspaceChanged();
        workspaceId = target.id;
        workspacePath = path;
      } catch {
        if (window?.webContents.getURL() === url && workspacePath.split("/")[1] !== slug &&
            (!supervisor.status.workspaceId || supervisor.status.workspaceId === workspaceId)) {
          await window?.loadURL(current.url + workspacePath);
        } else {
          current.note("Workspace daemon unavailable");
        }
        if (rescan) throw new Error("Cannot rescan this workspace");
      }
    }, {wait:true});
  }
}
let release: LocalRelease;
let exiting = false;
let servicesRequested = true;
let recoveryGeneration = 0;
let recovering: Promise<void> | undefined;
let preferences = { ...offlineDefaults };
const backupFolder = join(app.getPath("userData"), "Backups");
function backupNotice() {
  const message = app.getLocale().startsWith("zh")
    ? "自动备份包含工作区数据和密钥，删除后仍会保留。请通过 Open Automatic Backups… 单独管理。"
    : "Automatic backups contain workspace data and keys. They will remain after deletion. Manage them separately with Open Automatic Backups…";
  return message + "\n" + backupFolder;
}
const root = join(app.getPath("userData"), "workbench-colima");
const resources = app.isPackaged ? join(process.resourcesPath, "local") : join(app.getAppPath(), "resources", "local");

let machineStopped = false;
let removing = false;
let stopping: Promise<void> | undefined;
let phase = "Preparing local workspace";
const startupEvents: string[] = [];
function progress(message: string, status = startupStatus(message)) {
  const contents = window?.webContents;
  if (contents?.getURL() === startupURL) {
    void contents.executeJavaScript(renderStatus(status)).catch(() => { /* Window navigated or closed. */ });
  }
  if (message !== phase && !message.endsWith("%")) {
    startupEvents.push(new Date().toISOString() + " " + status.stage + " " + (status.reason ?? message));
    if (startupEvents.length > 20) startupEvents.shift();
  }
  phase = message;
  window?.setTitle?.("Multica Local — " + message);
  const percent = message.match(/(\d+)%$/);
  window?.setProgressBar?.(percent ? Number(percent[1]) / 100 : -1);
}
const bootstrap = new Bootstrap(app.getPath("userData"), resources, progress);

function showError(error: unknown, title = "Multica Local"): void {
  if (error instanceof StopCancelled) return;
  dialog.showErrorBox(title, error instanceof Error && !/[/\\]|postgres:|secret=|token=/i.test(error.message.replace("Start / Retry","Retry").replace("Start / Stop","Stop")) ? error.message : "Local operation failed. Check permissions, installation and free space, then retry.");
}

function action(operation: (current: LocalManager) => Promise<void>, waitForMaintenance = false): void {
  if (starting || stopping || exiting || removing) return;
  if (!manager) { showError(new Error("Choose Start / Retry to start the local machine.")); return; }
  const current = manager;
  const generation = recoveryGeneration;
  void current.runCurrent(() => operation(current),
    () => current === manager && generation === recoveryGeneration && !exiting && !stopping,
    waitForMaintenance).catch(showError);
}

function cancelRecovery(): void {
  resourceIPC?.reset();
  servicesRequested = false;
  recoveryGeneration++;
}

async function lastWorkspace(current: LocalManager): Promise<string | undefined> {
  const [last] = await session.defaultSession.cookies.get({ url: current.url, name: "last_workspace_slug" });
  return last?.value;
}

async function signIn(
  current: LocalManager,
  preferredWorkspaceSlug?: string,
  active = () => !exiting && servicesRequested,
): Promise<void> {
  let challengeDeadline: number | undefined;
  let failures = 0;
  while (active()) {
    await current.waitForServices(active);
    if (!active()) return;
    let cookies: string[];
    try {
      cookies = await current.signIn(5_000);
    } catch (error) {
      if (!active()) return;
      const pending = error instanceof ChallengeUnavailable;
      if (pending) {
        challengeDeadline ??= Date.now() + 65_000;
        if (Date.now() >= challengeDeadline) throw error;
      } else if (++failures >= 3) {
        throw error;
      }
      await wait(pending ? 2_000 : 1_000);
      continue;
    }
    await openWorkspace(current, cookies, preferredWorkspaceSlug, active);
    return;
  }
}

async function openWorkspace(
  current: LocalManager,
  cookies: string[],
  preferredWorkspaceSlug: string | undefined,
  canOpen: () => boolean,
): Promise<void> {
  if (!canOpen()) return;
  for (const header of cookies) {
    const [pair, ...attributes] = header.split(";");
    const index = pair.indexOf("=");
    const name = pair.slice(0, index);
    if (!authCookieNames.includes(name)) continue;
    const maxAge = attributes.map((part) => part.trim()).find((part) => /^max-age=/i.test(part));
    await session.defaultSession.cookies.set({
      url: current.url, name, value: pair.slice(index + 1), path: "/", sameSite: "lax",
      httpOnly: attributes.some((part) => part.trim().toLowerCase() === "httponly"),
      expirationDate: Date.now() / 1000 + (maxAge ? Number(maxAge.slice(8)) : 30 * 24 * 3600),
    });
  }
  await session.defaultSession.cookies.flushStore();
  if (!canOpen()) return;
  const initialized = await initializeBlankWorkspace(current, cookies, undefined, preferredWorkspaceSlug);
  if (!canOpen()) return;
  if (bootstrap.installationId) {
    ensureDaemon();
    workspaceId = initialized.workspaceId;
    workspacePath = initialized.path;
    localCookies = cookies;
    resourceIPC?.dispose();
    const host = { apiURL: current.apiURL, url: current.url };
    const auth = cookies.find(header => header.startsWith("multica_auth="))?.split(";")[0];
    const active = async () => {
      if (!auth) return false;
      const live = await session.defaultSession.cookies.get({ url: host.url, name: "multica_auth" });
      return live.length === 1 && auth === "multica_auth=" + live[0].value &&
        manager === current && current.apiURL === host.apiURL && current.url === host.url &&
        localCookies === cookies && current.state === "ready" &&
        servicesRequested && !exiting && !stopping && !removing && !recovering;
    };
    resourceIPC = new ResourceIPC(host, cookies, () => preferences.resourceDownloads,
      async () => supports(current.instance.release, release, "resourceProtocol") && await active());
    metrics?.stop();
    metrics = new MetricsScheduler(root, resources, host, cookies, current.instance.jwtSecret,
      async () => current.instance.release.head === release.head && await active());
    void metrics.start().catch(()=>undefined);
  }
  if (bootstrap.installationId && !supports(current.instance.release,release,"daemonProtocol"))
    current.note(compatibleBundle(current)
      ? "Use Upgrade to Bundled Version to enable local tools."
      : "Install a newer compatible Multica Local to enable local tools.");
  await window?.loadURL(`${current.url}${initialized.path}`);
  if (canOpen() && bootstrap.installationId && supports(current.instance.release,release,"resourceProtocol")) startResourceChecks();
  if (canOpen() && daemon && bootstrap.installationId && supports(current.instance.release,release,"daemonProtocol")) {
    void daemon.connect(current, cookies, initialized.workspaceId).catch(() => current.note("Local daemon unavailable"));
  }
}

function startResourceChecks() {
  resourceIPC?.start(() => net.isOnline(), () => {
    if (Notification.isSupported()) {
      new Notification({
        title: "Multica Local",
        body: app.getLocale().startsWith("zh") ? "资源包已更新" : "Resource package updated",
      }).show();
    }
  });
}

function ensureDaemon() {
  if (bootstrap.installationId) {
    daemon ??= new DaemonSupervisor(app.getPath("userData"), bootstrap.installationId, join(resources, "runtime/bin/multica"), decideTasks);
  }
}

function compatibleBundle(current: LocalManager) {
  const active = current.instance.release;
  return active.migration <= release.migration && active.postgresMajor === release.postgresMajor;
}

async function explainIncompatibleBundle() {
  await dialog.showMessageBox({
    type: "warning",
    message: app.getLocale().startsWith("zh")
      ? "当前应用无法升级此数据库。请安装兼容的新版 Multica Local 后再使用本地工具。"
      : "Install a newer compatible Multica Local to use local tools with this database.",
  });
}

async function offerServiceUpgrade(current: LocalManager, signal: AbortSignal) {
  const active = current.instance.release;
  if (!bootstrap.installationId || active.head === release.head) return;
  if (!compatibleBundle(current)) return explainIncompatibleBundle();

  const zh = app.getLocale().startsWith("zh");
  const disabled = [
    !supports(active,release,"daemonProtocol") && (zh ? "本地文件夹和智能体" : "Local folders and agents"),
    !supports(active,release,"resourceProtocol") && (zh ? "资源订阅" : "Resource subscriptions"),
  ].filter(Boolean).join(" · ");
  const versions = [active, release].map(r => r.version + " (" + r.head.slice(0, 8) + ")").join(" → ");
  const { response } = await dialog.showMessageBox({
    type: "question",
    message: zh ? "升级本地服务？" : "Upgrade local services?",
    detail: versions + "\n" + (disabled ? (zh ? "选择稍后将停用 " : "Unavailable if postponed · ") + disabled
      : (zh ? "选择稍后仍可使用本地工具。" : "Local tools remain available if postponed.")) +
      (zh ? "\n升级前自动备份到 " : "\nBackup before upgrade · ") + backupFolder,
    buttons: zh ? ["备份并升级", "稍后"] : ["Back Up and Upgrade", "Later"],
    defaultId: 0, cancelId: 1,
  });
  if (response !== 0 || signal.aborted) return;

  const previous = current.instance.id;
  const message = zh ? "正在备份并升级本地服务，请稍候" : "Backing up and upgrading local services";
  progress(message, { stage: "services", message, actions: [] });
  try {
    await privateDir(backupFolder);
    ensureDaemon();
    await replaceInstance(current, async () => {
      signal.throwIfAborted();
      await upgrade(current, join(backupFolder, `upgrade-${Date.now()}.multicabackup`), release);
    });
  } catch (error) {
    if (signal.aborted || current.needsRecovery || current.state !== "ready" || current.instance.id !== previous) throw error;
    if (error instanceof StopCancelled) return;
    current.note("Local service upgrade failed. Original workspace retained.");
    showError(error, zh ? "升级失败，将打开原工作区。如需恢复，请从 Restore Backup… 选择备份。" : "Upgrade failed. Opening the original workspace. Use Restore Backup… to recover a backup.");
    return;
  }
  await clearUpgradeCredentials(current);
}

async function clearUpgradeCredentials(current: LocalManager) {
  resourceIPC?.dispose();
  resourceIPC = undefined;
  metrics?.stop();
  metrics = undefined;
  localCookies = [];
  const { cookies } = session.defaultSession;
  await Promise.all(authCookieNames.map(name => cookies.remove(current.url, name)));
  await cookies.flushStore();
}

async function replaceInstance(current: LocalManager, operation: () => Promise<void>) {
  const previous = current.instance.id;
  await pauseDaemon();
  try {
    await operation();
  } catch (error) {
    if (!exiting && servicesRequested && !current.needsRecovery && current.state === "ready" &&
        current.instance.id === previous && supports(current.instance.release,release,"daemonProtocol")) {
      await daemon?.connect(current, localCookies, workspaceId).catch(() => current.note("Local daemon unavailable"));
    }
    throw error;
  }
}

async function selectBackupPath(): Promise<string | undefined> {
  const result = await dialog.showSaveDialog({ title: "Save local backup bundle", defaultPath: `multica-${Date.now()}.multicabackup`, buttonLabel: "Create Backup" });
  return result.canceled ? undefined : result.filePath;
}

let updates: LocalUpdates;
let preferenceWrites = Promise.resolve();

function changePreferences(change: Partial<typeof preferences>) {
  const write = preferenceWrites.then(async () => {
    if (removing || exiting) return;
    const next = { ...preferences, ...change };
    await saveOnlinePreferences(root, next);
    preferences = next;
  }).finally(menu);
  preferenceWrites = write.catch(() => {});
  return write;
}

let dialogs = Promise.resolve();
async function queuedMessage(options: Electron.MessageBoxOptions) {
  // Keep the network check independent, but give startup dialogs priority even on failure.
  await starting?.catch(() => undefined);
  const result = dialogs.then(() => {
    if (options.signal?.aborted || exiting) return { response: options.cancelId ?? -1, checkboxChecked: false };
    return options.signal && window ? dialog.showMessageBox(window, options) : dialog.showMessageBox(options);
  });
  dialogs = result.then(() => {}, () => {});
  return result;
}

function menu(): void {
  const zh = app.getLocale().startsWith("zh");
  Menu.setApplicationMenu(Menu.buildFromTemplate([
    { label: "Multica Local", submenu: [
      { label: app.getLocale().startsWith("zh") ? "设置 → 数据上报…" : "Settings → Task Reporting…",
        click: () => { void metrics?.open(workspaceId).catch(showError); } },
      { label: "Start / Retry", click: () => { void start().catch(showError); } },
      { label: "Stop Services", click: () => {
        void shutdown().catch(showError);
      } },
      { label: "Status", click: () => {
        const active = manager && serviceSnapshot(bootstrap.installationId ?? "", manager.instance, release);
        void dialog.showMessageBox({ type: "info", title: "Local Workbench", detail: "Multica Local · " + app.getVersion(), message: manager ? `Services: ${manager.state}\nDaemon: ${daemon?.status.state ?? "unavailable"} · ${daemon?.status.reason ?? ""}\nFrontend: ${manager.url}\nAPI: ${manager.apiURL}\nService: ${active?.serviceVersion}\nBundle: ${active?.bundledVersion}` : phase });
      } },
      { label: "Review Local Tasks…", click: () => action(async () => {
        const count = await daemon?.reviewTasks(async (id, phase, eligible) => {
          const result = await dialog.showMessageBox({
            type:"warning",message:"Local task · "+phase,
            detail:eligible ? id+"\nCheck existing file changes before starting another run." : id,
            buttons:eligible ? ["Close","Retry as a new run"] : ["Close"],cancelId:0,defaultId:0,
          });
          return result.response === 1;
        });
        if (!count) await dialog.showMessageBox({message:"No local tasks awaiting review in this workspace."});
      }) },
      { label: "Diagnostics", click: async () => {
        const events = await daemon?.diagnostics?.read().catch(() => []);
        const recent = events?.slice(-20).map(e => [e.time,e.event,e.reason,e.id,e.attempts,e.code].filter(v => v != null).join(" "));
        void dialog.showMessageBox({ type: "info", title: "Local Diagnostics", message: recent?.join("\n") || "No lifecycle events recorded.", detail:[...startupEvents, ...(manager?.diagnostics ?? [])].join("\n") });
      } },
      { type: "separator" },
      { label: zh ? "启动时自动检查更新" : "Check for Updates at Startup", type: "checkbox", checked: preferences.updateChecks, click: (item) => {
        const enabled = item.checked;
        void changePreferences({ updateChecks: enabled }).then(() => updates.changed(enabled)).catch(showError);
      } },
      { label: "Allow Optional Resource Downloads", type: "checkbox", checked: preferences.resourceDownloads, click: (item) => {
        void changePreferences({ resourceDownloads: item.checked }).then(() => {
          if (!preferences.resourceDownloads) resourceIPC?.dispose();
          else startResourceChecks();
        }).catch(showError);
      } },
      { label: zh ? "检查更新" : "Check for Updates", click: () => {
        if (!exiting && !removing) void updates.manual().catch(showError);
      } },
      { label: "Download Pinned Optional Resource", click: () => { void checkPublisherSource(root, "resources", preferences, resources).then((message) => dialog.showMessageBox({ message }), showError); } },
      { type: "separator" },
      { label: "Back Up…", click: () => action(async (current) => {
        const path = await selectBackupPath();
        if (!path) return;
        const active = () => !exiting && servicesRequested;
        await pauseDaemon();
        try { await backup(current, path, true, active); }
        finally {
          if (active() && current.state === "ready" && supports(current.instance.release,release,"daemonProtocol"))
            await daemon?.connect(current, localCookies, workspaceId);
        }
        if (active()) await dialog.showMessageBox({ message: "Backup completed", detail: "The backup bundle contains private data and keys. Store it securely." });
      }) },
      { label: "Open Automatic Backups…", click: () => {
        void (async () => {
          await privateDir(backupFolder);
          if (await shell.openPath(backupFolder)) throw new Error("Cannot open the automatic backup folder.");
        })().catch(showError);
      } },
      { label: "Restore Backup…", click: () => action(async (current) => {
        const selected = await dialog.showOpenDialog({ title: "Select a local backup bundle", properties: ["openDirectory"] });
        if (selected.canceled) return;
        const confirmation = await dialog.showMessageBox({ type: "warning", message: "Restore this backup as the active workbench?", detail: "The current instance will be stopped and retained. The restored workbench will open automatically.", buttons: ["Cancel", "Restore"], defaultId: 0, cancelId: 0 });
        if (confirmation.response !== 1) return;
        servicesRequested = true;
        await ensureMachine();
        await replaceInstance(current, () => restore(current, selected.filePaths[0], release));
        await session.defaultSession.clearStorageData();
        await signIn(current);
      }) },
      { label: "Upgrade to Bundled Version…", click: () => action(async (current) => {
        if (current.instance.release.head === release.head) { await dialog.showMessageBox({ message: "The bundled version is already active." }); return; }
        if (!compatibleBundle(current)) return explainIncompatibleBundle();
        const path = await selectBackupPath();
        if (!path) return;
        servicesRequested = true;
        const last = await lastWorkspace(current);
        await ensureMachine();
        await replaceInstance(current, () => upgrade(current, path, release));
        await clearUpgradeCredentials(current);
        await signIn(current, last);
      }) },
      { label: "Remove Local Installation…", click: () => action(async (current) => {
        const result = await dialog.showMessageBox({ type: "warning", message: "Keep or delete local workbench data?", detail: "Deleting removes only this installation and its dedicated machine. Previous installations and external backups are retained. Remove the app from Applications yourself after quitting.\n\n" + backupNotice(), buttons: ["Cancel", "Keep Data and Quit", "Delete Data…"], defaultId: 0, cancelId: 0 });
        if (result.response === 0) return;
        if (result.response === 2) {
          const confirm = await dialog.showMessageBox({ type: "warning", message: "Permanently delete this installation’s workspace data?", detail: backupNotice(), buttons: ["Cancel", "Delete Workspace Data"], defaultId: 0, cancelId: 0 });
          if (confirm.response !== 1) return;
          await pauseDaemon();
          cancelRecovery();
          await ensureMachine();
          removing = true;
          updates.cancel();
          try {
            await removeInstallation(current, "delete", async () => {
              await bootstrap.remove();
              machineStopped = true;
              manager = undefined;
            });
            await session.defaultSession.clearStorageData();
          } finally { removing = false; }
        } else { await pauseDaemon(); cancelRecovery(); if (!machineStopped) await removeInstallation(current, "keep", () => bootstrap.stop()); }
        updates.cancel();
        exiting = true; app.quit();
      }) },
      { type: "separator" },
      { role: "quit" },
    ] },
    { label: "Edit", submenu: [{ role: "undo" }, { role: "redo" }, { type: "separator" }, { role: "cut" }, { role: "copy" }, { role: "paste" }, { role: "selectAll" }] },
    { label: "View", submenu: [{ role: "reload" }, { role: "resetZoom" }, { role: "zoomIn" }, { role: "zoomOut" }, { role: "togglefullscreen" }] },
  ]));
}

let starting: Promise<void> | undefined;
let startupSignal: AbortController | undefined;

async function ensureMachine() {
  if (machineStopped) {
    await bootstrap.start();
    machineStopped = false;
  }
}

function shutdown(): Promise<void> {
  if (stopping) return stopping;
  cancelRecovery();
  startupSignal?.abort();
  bootstrap.cancel();
  stopping = (async () => {
    await starting?.catch(() => undefined);
    const current = manager;
    await current?.exclusive(async () => {
      try { await pauseDaemon(true); metrics?.stop(); }
      catch (error) {
        if (error instanceof StopCancelled) servicesRequested = true;
        throw error;
      }
      if (!machineStopped) await current.stop();
    }, { wait: true });
    // The VM may already be running even when engine validation was cancelled.
    await bootstrap.stop();
    machineStopped = true;
    progress("Stopped");
  })().catch(error => {
    if (!(error instanceof StopCancelled) && window?.webContents.getURL() === startupURL) {
      const message = "Shutdown incomplete. The local machine may still be running.";
      progress(message, { stage: "failed", message, actions: ["retry-stop"] });
    }
    throw error;
  }).finally(() => { stopping = undefined; });
  return stopping;
}

async function start(): Promise<void> {
  if (exiting || stopping || removing) return;
  servicesRequested = true;
  if (starting) return starting;
  const controller = new AbortController();
  startupSignal = controller;
  starting = (async () => {
    if (await bootstrap.pendingRemoval()) {
      manager = undefined;
      machineStopped = true;
      const choice = await dialog.showMessageBox({
        type: "warning", message: "Local removal was interrupted",
        detail: "The dedicated machine was removed. Finish deleting this installation’s remaining data?\n\n" + backupNotice(),
        buttons: ["Cancel", "Finish Deletion"], defaultId: 0, cancelId: 0,
      });
      if (choice.response === 1) {
        await bootstrap.finishRemoval();
        await session.defaultSession.clearStorageData();
        exiting = true;
        app.quit();
      } else progress("Removal paused. Choose Start / Retry to resume.");
      return;
    }
    if (!manager) {
      let source: string | undefined;
      if (await bootstrap.legacy()) {
        const choice = await dialog.showMessageBox({
          type: "warning", message: "Previous local workspace detected",
          detail: "Import a compatible backup or start a separate workspace. Your previous files will stay untouched.",
          buttons: ["Cancel", "Import Backup…", "Start Fresh"], defaultId: 1, cancelId: 0,
        });
        if (choice.response === 0) { progress("Cancelled. Choose Start / Retry"); return; }
        if (choice.response === 1) {
          const selected = await dialog.showOpenDialog({title:"Select a compatible backup",properties:["openDirectory"]});
          if (selected.canceled || !selected.filePaths[0]) { progress("Import cancelled"); return; }
          source = selected.filePaths[0];
        }
        await preferenceWrites;
        if (!await exists(join(root, "online.json"))) {
          await changePreferences(await onlinePreferences(join(app.getPath("userData"), "workbench")));
        }
      }
      if (exiting || !servicesRequested) return;
      void updates.start(preferences.updateChecks).catch(showError);
      release = parseRelease(JSON.parse(await readFile(join(resources, "release.json"), "utf8")));
      const docker = await bootstrap.start();
      machineStopped = false;
      progress("Preparing workspace services");
      const initial = new LocalManager(docker, root, resources, newInstance(release));
      await stopPendingImport(initial);
      if (source) {
        progress("Validating and importing backup");
        await restore(initial,source,release,{initial:true});
        manager = initial;
        await session.defaultSession.clearStorageData();
      } else {
        const instance = await loadInstance(root, release, async (selected, unselected) => {
          if (unselected) await new LocalManager(docker, root, resources, selected).stopInstance(unselected);
        });
        manager = new LocalManager(docker, root, resources, instance);
      }
    }
    await manager.exclusive(async () => {
      if (exiting || !servicesRequested) return;
      await ensureMachine();
      controller.signal.throwIfAborted();
      await manager!.start({ signal: controller.signal });
      controller.signal.throwIfAborted();
      const last = await lastWorkspace(manager!);
      controller.signal.throwIfAborted();
      await offerServiceUpgrade(manager!, controller.signal);
      controller.signal.throwIfAborted();
      progress("Opening workspace");
      await signIn(manager!, last);
    });
  })();
  try {
    await starting;
    if (!controller.signal.aborted && manager?.state === "ready") {
      const current = supports(manager.instance.release,release,"daemonProtocol");
      progress(current ? "Ready" : compatibleBundle(manager)
        ? "Local tools require Upgrade to Bundled Version…"
        : "Local tools require a newer compatible app");
    }
  } catch (error) {
    if (exiting || !servicesRequested) return;
    const failure = startupFailure(error);
    if (window && window.webContents.getURL() !== startupURL) await window.webContents.loadURL(startupURL);
    progress(failure.message, failure);
    if (manager?.state === "error") await manager.stop();
    if (!manager || manager.state === "stopped") {
      try {
        await bootstrap.stop();
        machineStopped = true;
      } catch {
        // Preserve the original startup failure when cleanup also fails.
        startupEvents.push(new Date().toISOString() + " Local machine cleanup failed");
      }
    }
    throw error;
  } finally { starting = undefined; startupSignal = undefined; }
}

async function recoverSession(): Promise<void> {
  const current = manager;
  if (!current || exiting || !servicesRequested) return;
  if (recovering) return recovering;
  resourceIPC?.reset();
  metrics?.stop();
  const generation = recoveryGeneration;
  const canRecover = () => !exiting && servicesRequested && generation === recoveryGeneration && current.state === "ready";
  recovering = current.exclusive(async () => {
    // Recovery refreshes a running instance and never starts stopped services.
    if (!canRecover()) return;
    const location = new URL(window?.webContents.getURL() || current.url);
    const preferredWorkspaceSlug = location.origin === current.url ? location.pathname.split("/")[1] : undefined;
    await signIn(current, preferredWorkspaceSlug, canRecover);
  }, { wait: true }).catch((error) => {
    if (canRecover()) showError(error);
  });
  try { await recovering; } finally { recovering = undefined; }
}

app.on("second-instance", () => { window?.show(); window?.focus(); });
app.on("before-quit", (event) => {
  if (exiting && !stopping) return;
  event.preventDefault();
  if (exiting) return;
  exiting = true;
  updates?.cancel();
  void shutdown().then(() => app.exit(0), (error) => {
    exiting = false;
    if (error instanceof StopCancelled) return;
    if (window?.webContents.getURL() !== startupURL) progress("Shutdown incomplete. Retry Stop or Quit.");
    showError(error);
  });
});

void app.whenReady().then(async () => {
  if (exiting) return;
  if (!await bootstrap.pendingRemoval()) await mkdir(root, { recursive: true, mode: 0o700 });
  preferences = await onlinePreferences(root);
  updates = new LocalUpdates({
    version: app.getVersion(), zh: app.getLocale().startsWith("zh"), now: Date.now,
    check: checkReleases,
    prompt: async (options, signal) => (await queuedMessage({ ...options, signal })).response,
    open: async url => openExternalSafely(url),
    enable: () => changePreferences({ updateChecks: true }),
    save: state => saveUpdateState(root, state),
  }, await readUpdateState(root));
  if (exiting) return;
  await session.defaultSession.setProxy({ mode: "direct" });
  // This partition has no cloud session, updater or external navigation.
  session.defaultSession.webRequest.onBeforeRequest((details, callback) => {
    try {
      const url = new URL(details.url);
      const allowed = manager && ["http:", "ws:"].includes(url.protocol) && url.hostname === "127.0.0.1" &&
        [String(manager.instance.webPort), String(manager.instance.apiPort)].includes(url.port);
      callback({ cancel: !allowed && !["data:", "blob:"].includes(url.protocol) });
    } catch { callback({ cancel: true }); }
  });
  window = new BrowserWindow({ width: 1280, height: 860, title: "Multica Local", webPreferences: { preload: join(dirname(fileURLToPath(import.meta.url)), "../preload/local.cjs"), sandbox: true, contextIsolation: true, nodeIntegration: false } });
  bindLocalIPC(ipcMain, window, () => manager?.url, localAction);
  window.webContents.setWindowOpenHandler(({ url }) => {
    const current = window?.webContents.getURL();
    if (manager && current && new URL(current).origin === manager.url &&
        (materialURL(url, "ui") || materialURL(url, "prd"))) {
      void Promise.resolve(openExternalSafely(url)).catch(showError);
    }
    return { action: "deny" };
  });
  window.webContents.on("will-navigate", (event, url) => {
    if (window?.webContents.getURL() === startupURL) {
      event.preventDefault();
      if (url === "multica-local:retry") void start().catch(showError);
      if (url === "multica-local:cancel") void shutdown().catch(showError);
      return;
    }
    const target = new URL(url);
    if (!manager || target.origin !== manager.url) { event.preventDefault(); return; }
    if (target.pathname === "/__local/session-recovery" || target.pathname === "/login") {
      event.preventDefault();
      void recoverSession();
    }
  });
  // Retained frontend images may predate the upgrade_required status.
  window.on("page-title-updated", event => {
    if (manager?.state === "ready" && !supports(manager.instance.release,release,"daemonProtocol")) event.preventDefault();
  });
  window.on("close", event => {
    if (daemon && !exiting) { event.preventDefault(); app.quit(); }
  });
  window.on("closed", () => { daemon?.grants?.cancel(); window = undefined; app.quit(); });
  menu();
  await window.webContents.loadURL(startupURL);
  await start();
}).catch(showError);
