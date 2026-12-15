// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createAuthStore } from "@multica/core/auth";
import type { ApiClient } from "@multica/core/api/client";
import type { LocalManager } from "./manager";
import { newInstance, type LocalRelease } from "./config";

const shell = vi.hoisted(() => ({
  navigate: undefined as undefined | ((event: { preventDefault: () => void }, url: string) => void),
  items: [] as { label?: string; submenu?: { label?: string; click?: () => void }[] }[],
  currentURL: "",
  events: new Map<string, (event: { preventDefault: () => void }) => void>(),
  vmStart: vi.fn(), vmStop: vi.fn(), vmCancel: vi.fn(),
  exit: vi.fn(),
  loadURL: vi.fn(async (url: string) => { shell.currentURL = url; }),
  saveDialog: vi.fn(),
  showErrorBox: vi.fn(),
  messageDialog: vi.fn(async () => ({ response: 1 })),
}));

vi.mock("electron", () => ({
  app: {
    setName: vi.fn(), commandLine: { appendSwitch: vi.fn() }, setPath: vi.fn(),
    getPath: () => "/synthetic-local-app", getAppPath: () => "/synthetic-local-resources",
    requestSingleInstanceLock: () => true,
    on: (name: string, handler: (event: { preventDefault: () => void }) => void) => { shell.events.set(name, handler); },
    whenReady: async () => {}, exit: shell.exit,
  },
  BrowserWindow: class {
    webContents = {
      setWindowOpenHandler: vi.fn(), getURL: () => shell.currentURL,
      on: (name: string, handler: typeof shell.navigate) => { if (name === "will-navigate") shell.navigate = handler; },
    };
    loadURL = shell.loadURL;
    on = vi.fn();
  },
  Menu: {
    buildFromTemplate: (items: typeof shell.items) => { shell.items = items; return items; },
    setApplicationMenu: vi.fn(),
  },
  dialog: { showSaveDialog: shell.saveDialog, showMessageBox: shell.messageDialog, showOpenDialog: vi.fn(async () => ({ canceled: false, filePaths: ["/synthetic-backup.multicabackup"] })), showErrorBox: shell.showErrorBox },
  session: { defaultSession: {
    clearStorageData: vi.fn(), setProxy: vi.fn(), webRequest: { onBeforeRequest: vi.fn() },
    cookies: { get: vi.fn(async () => []), set: vi.fn(), flushStore: vi.fn() },
  } },
}));
vi.mock("node:fs/promises", () => ({ mkdir: vi.fn(), readFile: vi.fn() }));
vi.mock("./config", async (original) => ({ ...await original<object>(), loadInstance: vi.fn() }));
vi.mock("./bootstrap", () => ({Bootstrap: class { start = shell.vmStart; stop = shell.vmStop; cancel = shell.vmCancel; legacy = vi.fn(); pendingRemoval = vi.fn(); }}));
vi.mock("./initialize", () => ({ initializeBlankWorkspace: vi.fn() }));
vi.mock("./online", () => ({ onlinePreferences: vi.fn(async () => ({})), offlineDefaults: {} }));
vi.mock("./backup", () => ({ backup: vi.fn() }));
vi.mock("./restore", () => ({ restore: vi.fn(), stopPendingImport: vi.fn() }));
vi.mock("./upgrade", () => ({ upgrade: vi.fn() }));
vi.mock("./request", () => ({ localRequest: vi.fn() }));
vi.mock("node:timers/promises", () => ({ setTimeout: vi.fn(async () => {}) }));

const release: LocalRelease = { schema: 1, version: "0.15.1-local.1", head: "a".repeat(40), upstream: "b".repeat(40), patches: [], migration: 900, postgresMajor: 17, architecture: "arm64", images: { backend: `sha256:${"a".repeat(64)}`, frontend: `sha256:${"b".repeat(64)}`, postgres: `sha256:${"c".repeat(64)}` } };
const instance = newInstance(release);
const workspacePath = "/local-workspace/issues";

beforeEach(async () => {
  vi.resetModules();
  vi.clearAllMocks();
  shell.currentURL = "";
  shell.events.clear();
  const { readFile } = await import("node:fs/promises");
  vi.mocked(readFile).mockResolvedValue(JSON.stringify(release));
  const { loadInstance } = await import("./config");
  vi.mocked(loadInstance).mockResolvedValue(instance);
  const { localRequest } = await import("./request");
  vi.mocked(localRequest).mockReset().mockResolvedValue(new Response(null, { status: 200 }));
  const { setTimeout: wait } = await import("node:timers/promises");
  vi.mocked(wait).mockReset().mockResolvedValue(undefined);
  const { initializeBlankWorkspace } = await import("./initialize");
  vi.mocked(initializeBlankWorkspace).mockResolvedValue({ version: 1, workspaceId: "same-workspace", requestId: instance.id, status: "skipped", path: workspacePath });
});

afterEach(() => vi.restoreAllMocks());

function localAuth() {
  const auth = createAuthStore({
    api: {} as ApiClient,
    storage: { getItem: () => null, setItem: vi.fn(), removeItem: vi.fn() },
    cookieAuth: true,
    onRecoverSession: () => shell.navigate!({ preventDefault: vi.fn() }, `http://127.0.0.1:${instance.webPort}/__local/session-recovery`),
  });
  auth.setState({ status: "authenticated", isLoading: false });
  return auth.getState().sessionExpired;
}

function expireSession(): void {
  localAuth()();
}

function click(label: string): void {
  shell.items[0].submenu!.find((item) => item.label === label)!.click!();
}

const settle = () => new Promise<void>((resolve) => setImmediate(resolve));

describe("explicit lifecycle intent takes priority over session recovery", () => {
  it.each(["before stop", "during stop", "after stop", "failed stop"])("keeps services stopped when expiry arrives %s until explicit Start", async (timing) => {
    const { LocalManager: Manager } = await import("./manager");
    const states: string[] = [];
    const start = vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; states.push("started"); });
    const signIn = vi.spyOn(Manager.prototype, "signIn").mockResolvedValue([]);
    let finishStop!: () => void;
    const stop = vi.spyOn(Manager.prototype, "stop").mockImplementation(async function (this: LocalManager) {
      this.state = "maintenance";
      await new Promise<void>((resolve) => { finishStop = resolve; });
      if (timing === "failed stop") { this.state = "error"; throw new Error("Synthetic stop failure"); }
      this.state = "stopped"; states.push("stopped");
    });
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(1));
    await settle();
    if (timing === "before stop") {
      let closeDialog!: (value: { canceled: boolean }) => void;
      shell.saveDialog.mockImplementation(() => new Promise((resolve) => { closeDialog = resolve; }));
      click("Back Up…");
      await vi.waitFor(() => expect(shell.saveDialog).toHaveBeenCalledOnce());
      expireSession();
      click("Stop Services");
      closeDialog({ canceled: true });
    } else click("Stop Services");
    await vi.waitFor(() => expect(stop).toHaveBeenCalledOnce());
    if (timing !== "after stop") { expireSession(); expireSession(); }
    finishStop();
    await settle(); await settle();
    expireSession();
    await settle();
    expect(states).toEqual(timing === "failed stop" ? ["started"] : ["started", "stopped"]);
    expect(start).toHaveBeenCalledTimes(1);
    expect(signIn).toHaveBeenCalledTimes(1);
    expect(shell.loadURL).toHaveBeenCalledTimes(1);
    expect(shell.showErrorBox).toHaveBeenCalledTimes(timing === "failed stop" ? 1 : 0);

    click("Start / Retry");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(2));
    await settle();
    expireSession();
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(3));
    expect(start).toHaveBeenCalledTimes(2);
    expect(signIn).toHaveBeenCalledTimes(3);
  });

  it("cancels a recovery waiting behind backup when quitting", async () => {
    const { LocalManager: Manager } = await import("./manager");
    const start = vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
    const signIn = vi.spyOn(Manager.prototype, "signIn").mockResolvedValue([]);
    const stop = vi.spyOn(Manager.prototype, "stop").mockImplementation(async function (this: LocalManager) { this.state = "stopped"; });
    let closeDialog!: (value: { canceled: boolean }) => void;
    shell.saveDialog.mockImplementation(() => new Promise((resolve) => { closeDialog = resolve; }));
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(1));
    click("Back Up…");
    await vi.waitFor(() => expect(shell.saveDialog).toHaveBeenCalledOnce());
    expireSession();
    shell.events.get("before-quit")!({ preventDefault: vi.fn() });
    closeDialog({ canceled: true });
    await vi.waitFor(() => expect(shell.exit).toHaveBeenCalledWith(0));
    expect(stop).toHaveBeenCalledOnce();
    expect(start).toHaveBeenCalledOnce();
    expect(signIn).toHaveBeenCalledOnce();
    expect(shell.loadURL).toHaveBeenCalledOnce();
    expect(shell.showErrorBox).not.toHaveBeenCalled();
  });

  it("does not navigate after explicit Stop arrives during an in-flight sign-in", async () => {
    const { LocalManager: Manager } = await import("./manager");
    vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
    const signIn = vi.spyOn(Manager.prototype, "signIn").mockResolvedValue([]);
    const stop = vi.spyOn(Manager.prototype, "stop").mockImplementation(async function (this: LocalManager) { this.state = "stopped"; });
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(1));
    let finish!: (cookies: string[]) => void;
    signIn.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
    expireSession();
    await vi.waitFor(() => expect(signIn).toHaveBeenCalledTimes(2));
    click("Stop Services");
    finish([]);
    await vi.waitFor(() => expect(stop).toHaveBeenCalledOnce());
    expect(shell.loadURL).toHaveBeenCalledOnce();
    expect(shell.showErrorBox).not.toHaveBeenCalled();
  });

  it("reopens the last workspace after a previous process left an unused challenge", async () => {
    const { LocalManager: Manager, ChallengeUnavailable } = await import("./manager");
    const { session } = await import("electron");
    vi.mocked(session.defaultSession.cookies.get).mockResolvedValueOnce([{ name: "last_workspace_slug", value: "second", sameSite: "lax", hostOnly: true, httpOnly: false, secure: false, session: false }]);
    vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
    const signIn = vi.spyOn(Manager.prototype, "signIn").mockResolvedValue([]);
    for (let i = 0; i < 4; i++) signIn.mockRejectedValueOnce(new ChallengeUnavailable());
    const { initializeBlankWorkspace } = await import("./initialize");
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledOnce());
    expect(initializeBlankWorkspace).toHaveBeenCalledWith(expect.anything(), [], undefined, "second");
    expect(shell.showErrorBox).not.toHaveBeenCalled();
  });

  it("passes the active workspace to initialization after switching between workspaces", async () => {
    const { LocalManager: Manager } = await import("./manager");
    vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
    vi.spyOn(Manager.prototype, "signIn").mockResolvedValue([]);
    const { initializeBlankWorkspace } = await import("./initialize");
    vi.mocked(initializeBlankWorkspace).mockImplementation(async (current, _cookies, _template, slug = "first") => ({ version: 1, workspaceId: slug, requestId: current.instance.id, status: "skipped", path: `/${slug}/issues` }));
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(1));
    for (const [index, slug] of ["second", "first"].entries()) {
      await settle();
      shell.currentURL = `http://127.0.0.1:${instance.webPort}/${slug}/issues`;
      expireSession();
      await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(index + 2));
      expect(initializeBlankWorkspace).toHaveBeenLastCalledWith(expect.anything(), [], undefined, slug);
      expect(shell.loadURL).toHaveBeenLastCalledWith(`http://127.0.0.1:${instance.webPort}/${slug}/issues`);
    }
  });

  it.each(["Restore Backup…", "Upgrade to Bundled Version…"])("allows an explicit %s after Stop to reopen the workbench", async (label) => {
    const { LocalManager: Manager } = await import("./manager");
    vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
    const signIn = vi.spyOn(Manager.prototype, "signIn").mockResolvedValue([]);
    const stop = vi.spyOn(Manager.prototype, "stop").mockImplementation(async function (this: LocalManager) { this.state = "stopped"; });
    const { readFile } = await import("node:fs/promises");
    vi.mocked(readFile).mockResolvedValue(JSON.stringify({ ...release, head: "d".repeat(40) }));
    const { restore } = await import("./restore");
    const { upgrade } = await import("./upgrade");
    const operation = label === "Restore Backup…" ? restore : upgrade;
    vi.mocked(operation).mockImplementation(async (current) => { current.state = "ready"; });
    shell.saveDialog.mockResolvedValue({ canceled: false, filePath: "/synthetic-backup.multicabackup" });
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(1));
    await settle();
    click("Stop Services");
    await vi.waitFor(() => expect(stop).toHaveBeenCalledOnce());
    await settle();
    expireSession();
    await settle();
    expect(signIn).toHaveBeenCalledOnce();
    click(label);
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(2));
    expect(operation).toHaveBeenCalledOnce();
    expect(signIn).toHaveBeenCalledTimes(2);
    expect(shell.showErrorBox).not.toHaveBeenCalled();
  });
});

describe("local shell recovery during backup", () => {
  it("waits for restarted services and retries transient sign-in without another 401", async () => {
    const { LocalManager: Manager } = await import("./manager");
    const start = vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
    const signIn = vi.spyOn(Manager.prototype, "signIn")
      .mockResolvedValue([])
      .mockResolvedValueOnce([])
      .mockRejectedValueOnce(new Error("Local API was temporarily unavailable"));
    const { localRequest } = await import("./request");

    let closeDialog!: (value: { canceled: boolean; filePath: string }) => void;
    shell.saveDialog.mockImplementation(() => new Promise((resolve) => { closeDialog = resolve; }));
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledOnce());
    vi.mocked(localRequest).mockClear();
    for (let i = 0; i < 8; i++) vi.mocked(localRequest).mockResolvedValueOnce(new Response(null, { status: 503 }));
    const originalURL = shell.currentURL;
    await settle();
    click("Back Up…");
    await vi.waitFor(() => expect(shell.saveDialog).toHaveBeenCalledOnce());
    const expire = localAuth();
    expire();
    expire();
    expect(signIn).toHaveBeenCalledOnce();
    closeDialog({ canceled: false, filePath: "/synthetic-backup.multicabackup" });

    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(2));
    expect(localRequest).toHaveBeenCalledTimes(12);
    expect(signIn).toHaveBeenCalledTimes(3);
    expect(start).toHaveBeenCalledOnce();
    expect(shell.loadURL).toHaveBeenLastCalledWith(originalURL);
    expect(shell.showErrorBox).not.toHaveBeenCalled();
  });

  it("starts a new recovery on the same page after the previous attempts are exhausted", async () => {
    const { LocalManager: Manager } = await import("./manager");
    vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
    const signIn = vi.spyOn(Manager.prototype, "signIn")
      .mockRejectedValue(new Error("Local API unavailable"))
      .mockResolvedValueOnce([]);
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledOnce());
    const originalURL = shell.currentURL;
    const expire = localAuth();
    expire();
    await vi.waitFor(() => expect(shell.showErrorBox).toHaveBeenCalledOnce());
    expect(signIn).toHaveBeenCalledTimes(4);
    expect(shell.loadURL).toHaveBeenCalledOnce();

    signIn.mockResolvedValue([]);
    expire();
    expire();
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(2));
    expect(signIn).toHaveBeenCalledTimes(5);
    expect(shell.loadURL).toHaveBeenLastCalledWith(originalURL);
  });

  it.each(["Stop Services", "Quit"])("cancels retries when the user chooses %s", async (action) => {
    const { LocalManager: Manager } = await import("./manager");
    vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
    const signIn = vi.spyOn(Manager.prototype, "signIn")
      .mockResolvedValue([])
      .mockResolvedValueOnce([])
      .mockRejectedValueOnce(new Error("Local API unavailable"));
    const stop = vi.spyOn(Manager.prototype, "stop").mockImplementation(async function (this: LocalManager) { this.state = "stopped"; });
    const { setTimeout: wait } = await import("node:timers/promises");
    let finishDelay!: () => void;
    vi.mocked(wait).mockImplementationOnce(() => new Promise<void>((resolve) => { finishDelay = resolve; }));
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledOnce());

    expireSession();
    await vi.waitFor(() => expect(wait).toHaveBeenCalledOnce());
    if (action === "Quit") shell.events.get("before-quit")!({ preventDefault: vi.fn() });
    else click(action);
    finishDelay();
    await vi.waitFor(() => expect(stop).toHaveBeenCalledOnce());
    if (action === "Quit") await vi.waitFor(() => expect(shell.exit).toHaveBeenCalledWith(0));
    expect(signIn).toHaveBeenCalledTimes(2);
    expect(shell.loadURL).toHaveBeenCalledOnce();
    expect(shell.showErrorBox).not.toHaveBeenCalled();
  });

  it.each(["cancel", "complete", "fail"] as const)("waits for the backup dialog to %s, coalesces expiry and returns to the same workspace", async (outcome) => {
    // Keep the real maintenance lock and start/recovery navigation handlers.
    const { LocalManager: Manager } = await import("./manager");
    const start = vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
    const signIn = vi.spyOn(Manager.prototype, "signIn").mockResolvedValue([]);
    let closeDialog!: (value: { canceled: boolean; filePath?: string }) => void;
    let failDialog!: (error: Error) => void;
    shell.saveDialog.mockImplementation(() => new Promise((resolve, reject) => { closeDialog = resolve; failDialog = reject; }));
    await import("./index");
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(1));
    const originalURL = shell.loadURL.mock.calls[0][0];
    shell.items[0].submenu!.find((item) => item.label === "Back Up…")!.click!();
    await vi.waitFor(() => expect(shell.saveDialog).toHaveBeenCalledOnce());

    const expire = () => {
      const event = { preventDefault: vi.fn() };
      shell.navigate!(event, `http://127.0.0.1:${instance.webPort}/__local/session-recovery`);
      expect(event.preventDefault).toHaveBeenCalledOnce();
    };
    const renderer = () => {
      const store = createAuthStore({
        api: {} as ApiClient,
        storage: { getItem: () => null, setItem: vi.fn(), removeItem: vi.fn() },
        cookieAuth: true, onRecoverSession: expire,
      });
      store.setState({ status: "authenticated", isLoading: false });
      return store;
    };
    const auth = renderer();
    auth.getState().sessionExpired();
    auth.getState().sessionExpired();
    auth.getState().sessionExpired();
    await Promise.resolve();
    expect(signIn).toHaveBeenCalledTimes(1);
    expect(shell.showErrorBox).not.toHaveBeenCalled();
    if (outcome === "fail") failDialog(new Error("Synthetic dialog failure"));
    else closeDialog({ canceled: outcome === "cancel", filePath: "/synthetic-backup.multicabackup" });

    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(2));
    expect(shell.loadURL).toHaveBeenLastCalledWith(originalURL);
    expect(originalURL).toBe(`http://127.0.0.1:${instance.webPort}${workspacePath}`);
    expect(signIn).toHaveBeenCalledTimes(2);
    expect(start).toHaveBeenCalledTimes(1);
    const { backup } = await import("./backup");
    expect(backup).toHaveBeenCalledTimes(outcome === "complete" ? 1 : 0);
    expect(shell.showErrorBox).toHaveBeenCalledTimes(outcome === "fail" ? 1 : 0);

    // A later expiry must initiate another recovery after the first settles.
    await new Promise<void>((resolve) => setImmediate(resolve));
    renderer().getState().sessionExpired();
    await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledTimes(3));
    expect(shell.loadURL).toHaveBeenLastCalledWith(originalURL);
  });
});

it("keeps the application available to retry a failed machine stop", async () => {
  const {LocalManager:Manager}=await import("./manager");
  vi.spyOn(Manager.prototype,"start").mockResolvedValue();
  vi.spyOn(Manager.prototype,"signIn").mockResolvedValue([]);
  vi.spyOn(Manager.prototype,"stop").mockRejectedValueOnce(new Error("stop failed")).mockResolvedValue();
  await import("./index");
  await vi.waitFor(()=>expect(shell.loadURL).toHaveBeenCalled());
  const quit=()=>shell.events.get("before-quit")!({preventDefault:vi.fn()});
  quit();
  await vi.waitFor(()=>expect(shell.showErrorBox).toHaveBeenCalled());
  expect(shell.exit).not.toHaveBeenCalled();
  quit();
  await vi.waitFor(()=>expect(shell.exit).toHaveBeenCalledWith(0));
});

it("checks the machine on quit even if resumed engine validation is cancelled", async () => {
  const { LocalManager: Manager } = await import("./manager");
  vi.spyOn(Manager.prototype, "start").mockImplementation(async function (this: LocalManager) { this.state = "ready"; });
  vi.spyOn(Manager.prototype, "stop").mockImplementation(async function (this: LocalManager) { this.state = "stopped"; });
  vi.spyOn(Manager.prototype, "signIn").mockResolvedValue([]);
  await import("./index");
  await vi.waitFor(() => expect(shell.loadURL).toHaveBeenCalledOnce());
  click("Stop Services");
  await vi.waitFor(() => expect(shell.vmStop).toHaveBeenCalledOnce());
  shell.vmStart.mockImplementationOnce(() => new Promise((_, reject) => {
    shell.vmCancel.mockImplementationOnce(() => reject(new Error("cancel validation")));
  }));
  click("Start / Retry");
  await vi.waitFor(() => expect(shell.vmStart).toHaveBeenCalledTimes(2));
  shell.events.get("before-quit")!({ preventDefault: vi.fn() });
  await vi.waitFor(() => expect(shell.exit).toHaveBeenCalledWith(0));
  expect(shell.vmStop).toHaveBeenCalledTimes(2);
});
