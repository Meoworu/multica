import { app, BrowserWindow, dialog, Menu, session } from "electron";
import { join } from "node:path";
import { mkdir, readFile } from "node:fs/promises";
import { setTimeout as wait } from "node:timers/promises";
import { parseRelease, loadInstance, type LocalRelease } from "./config";
import { findLocalDocker } from "./docker";
import { ChallengeUnavailable, LocalManager } from "./manager";
import { backup } from "./backup";
import { restore } from "./restore";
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
const root = join(app.getPath("userData"), "workbench");
const resources = app.isPackaged ? join(process.resourcesPath, "local") : join(app.getAppPath(), "resources", "local");

function showError(error: unknown): void {
  dialog.showErrorBox("Multica Local", error instanceof Error ? error.message : "Local operation failed");
}

function action(operation: (current: LocalManager) => Promise<void>, waitForMaintenance = false): void {
  if (!manager) { showError(new Error("Docker is not ready. Start Docker Desktop and choose Start / Retry.")); return; }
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
        cancelRecovery();
        action(async (current) => { await current.stop(); }, true);
      } },
      { label: "Status", click: () => {
        void dialog.showMessageBox({ type: "info", title: "Local Workbench", message: manager ? `Services: ${manager.state}\nFrontend: ${manager.url}\nAPI: ${manager.apiURL}\nVersion: ${manager.instance.release.version}` : "Services not ready. Start Docker Desktop and retry." });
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
        await upgrade(current, path, release);
        await session.defaultSession.clearStorageData();
        await signIn(current, last);
      }) },
      { label: "Remove Local Installation…", click: () => action(async (current) => {
        const result = await dialog.showMessageBox({ type: "warning", message: "Keep or delete local workbench data?", detail: "Deleting removes all workbench instances stored by this local application. Separately saved backup bundles are retained. Remove the app from Applications yourself after quitting.", buttons: ["Cancel", "Keep Data and Quit", "Delete Data…"], defaultId: 0, cancelId: 0 });
        if (result.response === 0) return;
        if (result.response === 2) {
          const confirm = await dialog.showMessageBox({ type: "warning", message: "Permanently delete all local workbench data?", buttons: ["Cancel", "Delete All Local Data"], defaultId: 0, cancelId: 0 });
          if (confirm.response !== 1) return;
          cancelRecovery();
          await removeInstallation(current, "delete");
          await session.defaultSession.clearStorageData();
        } else { cancelRecovery(); await removeInstallation(current, "keep"); }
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
async function start(): Promise<void> {
  if (exiting) return;
  servicesRequested = true;
  if (starting) return starting;
  starting = (async () => {
    if (!manager) {
      release = parseRelease(JSON.parse(await readFile(join(resources, "release.json"), "utf8")));
      const docker = await findLocalDocker();
      const instance = await loadInstance(root, release, async (selected, unselected) => {
        if (unselected) await new LocalManager(docker, root, resources, selected).stopInstance(unselected);
      });
      manager = new LocalManager(docker, root, resources, instance);
    }
    await manager.exclusive(async () => {
      if (exiting || !servicesRequested) return;
      await manager!.start();
      await signIn(manager!, await lastWorkspace(manager!));
    });
  })();
  try { await starting; } finally { starting = undefined; }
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
  if (exiting) return;
  event.preventDefault();
  exiting = true;
  cancelRecovery();
  void (async () => {
    try { await boot; await manager?.exclusive(() => manager!.stop(), { wait: true }); } catch { /* Preserve data even when Docker is unavailable. */ }
    app.exit(0);
  })();
});

const boot = app.whenReady().then(async () => {
  await mkdir(root, { recursive: true, mode: 0o700 });
  preferences = await onlinePreferences(root);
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
