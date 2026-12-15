import { app, BrowserWindow, dialog, Menu, session } from "electron";
import { join } from "node:path";
import { mkdir, readFile } from "node:fs/promises";
import { setTimeout as wait } from "node:timers/promises";
import { newInstance, parseRelease, loadInstance, type LocalRelease } from "./config";
import { Bootstrap } from "./bootstrap";
import { ChallengeUnavailable, LocalManager } from "./manager";
import { backup } from "./backup";
import { restore, stopPendingImport } from "./restore";
import { upgrade } from "./upgrade";
import { initializeBlankWorkspace } from "./initialize";
import { removeInstallation } from "./uninstall";
import { onlinePreferences, saveOnlinePreferences, checkPublisherSource, offlineDefaults } from "./online";

app.setName("Multica Local");
app.commandLine.appendSwitch("disable-background-networking");
app.commandLine.appendSwitch("dns-prefetch-disable");
app.commandLine.appendSwitch("disable-component-update");
app.setPath("userData", join(app.getPath("appData"), "Multica Local"));
if (!app.requestSingleInstanceLock()) app.exit(0);

let window: BrowserWindow | undefined;
let manager: LocalManager | undefined;
let release: LocalRelease;
let exiting = false;
let servicesRequested = true;
let recoveryGeneration = 0;
let recovering: Promise<void> | undefined;
let preferences = { ...offlineDefaults };
const root = join(app.getPath("userData"), "workbench-colima");
const resources = app.isPackaged ? join(process.resourcesPath, "local") : join(app.getAppPath(), "resources", "local");

let machineStopped = false;
let removing = false;
let stopping: Promise<void> | undefined;
let phase = "Preparing local workspace";
function progress(message: string) {
  phase = message;
  window?.setTitle?.("Multica Local — " + message);
  const percent = message.match(/(\d+)%$/);
  window?.setProgressBar?.(percent ? Number(percent[1]) / 100 : -1);
}
const bootstrap = new Bootstrap(app.getPath("userData"), resources, progress);

function showError(error: unknown): void {
  dialog.showErrorBox("Multica Local", error instanceof Error && !/[/\\]|postgres:|secret=|token=/i.test(error.message.replace("Start / Retry","Retry").replace("Start / Stop","Stop")) ? error.message : "Local operation failed. Check permissions, installation and free space, then retry.");
}

function action(operation: (current: LocalManager) => Promise<void>, waitForMaintenance = false): void {
  if (stopping || exiting || removing) return;
  if (!manager) { showError(new Error("Choose Start / Retry to start the local machine.")); return; }
  void manager.exclusive(() => operation(manager!), { wait: waitForMaintenance }).catch(showError);
}

function cancelRecovery(): void {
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
    if (!["multica_auth", "multica_csrf", "multica_csrf_session"].includes(name)) continue;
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
  await window?.loadURL(`${current.url}${initialized.path}`);
}

async function selectBackupPath(): Promise<string | undefined> {
  const result = await dialog.showSaveDialog({ title: "Save local backup bundle", defaultPath: `multica-${Date.now()}.multicabackup`, buttonLabel: "Create Backup" });
  return result.canceled ? undefined : result.filePath;
}

function menu(): void {
  Menu.setApplicationMenu(Menu.buildFromTemplate([
    { label: "Multica Local", submenu: [
      { label: "Start / Retry", click: () => { void start().catch(showError); } },
      { label: "Stop Services", click: () => {
        void shutdown().catch(showError);
      } },
      { label: "Status", click: () => {
        void dialog.showMessageBox({ type: "info", title: "Local Workbench", message: manager ? `Services: ${manager.state}\nFrontend: ${manager.url}\nAPI: ${manager.apiURL}\nVersion: ${manager.instance.release.version}` : phase });
      } },
      { label: "Diagnostics", click: () => {
        void dialog.showMessageBox({ type: "info", title: "Local Diagnostics", message: manager?.diagnostics.join("\n") || "No lifecycle events recorded." });
      } },
      { type: "separator" },
      { label: "Allow Update Checks", type: "checkbox", checked: preferences.updateChecks, click: (item) => {
        preferences.updateChecks = item.checked;
        void saveOnlinePreferences(root, preferences).catch(showError);
      } },
      { label: "Allow Optional Resource Downloads", type: "checkbox", checked: preferences.resourceDownloads, click: (item) => {
        preferences.resourceDownloads = item.checked;
        void saveOnlinePreferences(root, preferences).catch(showError);
      } },
      { label: "Check Publisher Metadata", click: () => { void checkPublisherSource(root, "update", preferences, resources).then((message) => dialog.showMessageBox({ message }), showError); } },
      { label: "Download Pinned Optional Resource", click: () => { void checkPublisherSource(root, "resources", preferences, resources).then((message) => dialog.showMessageBox({ message }), showError); } },
      { type: "separator" },
      { label: "Back Up…", click: () => action(async (current) => {
        const path = await selectBackupPath();
        if (!path) return;
        const active = () => !exiting && servicesRequested;
        await backup(current, path, true, active);
        if (active()) await dialog.showMessageBox({ message: "Backup completed", detail: "The backup bundle contains private data and keys. Store it securely." });
      }) },
      { label: "Restore Backup…", click: () => action(async (current) => {
        const selected = await dialog.showOpenDialog({ title: "Select a local backup bundle", properties: ["openDirectory"] });
        if (selected.canceled) return;
        const confirmation = await dialog.showMessageBox({ type: "warning", message: "Restore this backup as the active workbench?", detail: "The current instance will be stopped and retained. The restored workbench will open automatically.", buttons: ["Cancel", "Restore"], defaultId: 0, cancelId: 0 });
        if (confirmation.response !== 1) return;
        servicesRequested = true;
        await ensureMachine();
        await restore(current, selected.filePaths[0], release);
        await session.defaultSession.clearStorageData();
        await signIn(current);
      }) },
      { label: "Upgrade to Bundled Version…", click: () => action(async (current) => {
        if (current.instance.release.head === release.head) { await dialog.showMessageBox({ message: "The bundled version is already active." }); return; }
        const path = await selectBackupPath();
        if (!path) return;
        servicesRequested = true;
        const last = await lastWorkspace(current);
        await ensureMachine();
        await upgrade(current, path, release);
        await session.defaultSession.clearStorageData();
        await signIn(current, last);
      }) },
      { label: "Remove Local Installation…", click: () => action(async (current) => {
        const result = await dialog.showMessageBox({ type: "warning", message: "Keep or delete local workbench data?", detail: "Deleting removes only this installation and its dedicated machine. Previous installations and external backups are retained. Remove the app from Applications yourself after quitting.", buttons: ["Cancel", "Keep Data and Quit", "Delete Data…"], defaultId: 0, cancelId: 0 });
        if (result.response === 0) return;
        if (result.response === 2) {
          const confirm = await dialog.showMessageBox({ type: "warning", message: "Permanently delete all local workbench data?", buttons: ["Cancel", "Delete All Local Data"], defaultId: 0, cancelId: 0 });
          if (confirm.response !== 1) return;
          cancelRecovery();
          await ensureMachine();
          removing = true;
          try {
            await removeInstallation(current, "delete", async () => {
              await bootstrap.remove();
              machineStopped = true;
              manager = undefined;
            });
            await session.defaultSession.clearStorageData();
          } finally { removing = false; }
        } else { cancelRecovery(); if (!machineStopped) await removeInstallation(current, "keep", () => bootstrap.stop()); }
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
      if (!machineStopped) await current.stop();
    }, { wait: true });
    // The VM may already be running even when engine validation was cancelled.
    await bootstrap.stop();
    machineStopped = true;
    progress("Stopped");
  })().finally(() => { stopping = undefined; });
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
        detail: "The dedicated machine was removed. Finish deleting this installation’s remaining data?",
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
      release = parseRelease(JSON.parse(await readFile(join(resources, "release.json"), "utf8")));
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
        const previous = await onlinePreferences(join(app.getPath("userData"), "workbench"));
        await saveOnlinePreferences(root,previous);
        preferences = previous;
        menu();
      }
      if (exiting || !servicesRequested) return;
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
      progress("Opening workspace");
      await signIn(manager!, await lastWorkspace(manager!));
    });
  })();
  try { await starting; if (manager?.state === "ready") progress("Ready"); }
  catch (error) {
    progress("Startup incomplete. Choose Start / Retry");
    if (exiting || !servicesRequested) return;
    if (manager?.state === "error") await manager.stop();
    if (!manager || manager.state === "stopped") {
      await bootstrap.stop();
      machineStopped = true;
    }
    throw error;
  } finally { starting = undefined; startupSignal = undefined; }
}

async function recoverSession(): Promise<void> {
  const current = manager;
  if (!current || exiting || !servicesRequested) return;
  if (recovering) return recovering;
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
  void shutdown().then(() => app.exit(0), (error) => {
    exiting = false;
    progress("Shutdown incomplete. Retry Stop or Quit.");
    showError(error);
  });
});

void app.whenReady().then(async () => {
  if (exiting) return;
  if (!await bootstrap.pendingRemoval()) await mkdir(root, { recursive: true, mode: 0o700 });
  preferences = await onlinePreferences(root);
  if (exiting) return;
  await session.defaultSession.setProxy({ mode: "direct" });
  // This partition has no cloud session, updater, agent runtime or external navigation.
  session.defaultSession.webRequest.onBeforeRequest((details, callback) => {
    try {
      const url = new URL(details.url);
      const allowed = manager && ["http:", "ws:"].includes(url.protocol) && url.hostname === "127.0.0.1" &&
        [String(manager.instance.webPort), String(manager.instance.apiPort)].includes(url.port);
      callback({ cancel: !allowed && !["data:", "blob:"].includes(url.protocol) });
    } catch { callback({ cancel: true }); }
  });
  window = new BrowserWindow({ width: 1280, height: 860, title: "Multica Local", webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false } });
  window.webContents.setWindowOpenHandler(() => ({ action: "deny" }));
  window.webContents.on("will-navigate", (event, url) => {
    const target = new URL(url);
    if (!manager || target.origin !== manager.url) { event.preventDefault(); return; }
    if (target.pathname === "/__local/session-recovery" || target.pathname === "/login") {
      event.preventDefault();
      void recoverSession();
    }
  });
  window.on("closed", () => { window = undefined; app.quit(); });
  menu();
  await start();
}).catch(showError);
