// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createAuthStore } from "@multica/core/auth";
import type { ApiClient } from "@multica/core/api/client";
import type { LocalManager } from "./manager";
import { newInstance, type LocalRelease } from "./config";

const shell = vi.hoisted(() => ({
  navigate: undefined as undefined | ((event: { preventDefault: () => void }, url: string) => void),
  items: [] as { label?: string; submenu?: { label?: string; click?: () => void }[] }[],
  loadURL: vi.fn(async (_url: string) => {}),
  saveDialog: vi.fn(),
  showErrorBox: vi.fn(),
}));

vi.mock("electron", () => ({
  app: {
    setName: vi.fn(), commandLine: { appendSwitch: vi.fn() }, setPath: vi.fn(),
    getPath: () => "/synthetic-local-app", getAppPath: () => "/synthetic-local-resources",
    requestSingleInstanceLock: () => true, on: vi.fn(), whenReady: async () => {},
  },
  BrowserWindow: class {
    webContents = {
      setWindowOpenHandler: vi.fn(),
      on: (name: string, handler: typeof shell.navigate) => { if (name === "will-navigate") shell.navigate = handler; },
    };
    loadURL = shell.loadURL;
    on = vi.fn();
  },
  Menu: {
    buildFromTemplate: (items: typeof shell.items) => { shell.items = items; return items; },
    setApplicationMenu: vi.fn(),
  },
  dialog: { showSaveDialog: shell.saveDialog, showMessageBox: vi.fn(async () => ({})), showErrorBox: shell.showErrorBox },
  session: { defaultSession: {
    setProxy: vi.fn(), webRequest: { onBeforeRequest: vi.fn() },
    cookies: { set: vi.fn(), flushStore: vi.fn() },
  } },
}));
vi.mock("node:fs/promises", () => ({ mkdir: vi.fn(), readFile: vi.fn() }));
vi.mock("./config", async (original) => ({ ...await original<object>(), loadInstance: vi.fn() }));
vi.mock("./docker", async (original) => ({ ...await original<object>(), findLocalDocker: vi.fn() }));
vi.mock("./initialize", () => ({ initializeBlankWorkspace: vi.fn() }));
vi.mock("./online", () => ({ onlinePreferences: vi.fn(async () => ({})), offlineDefaults: {} }));
vi.mock("./backup", () => ({ backup: vi.fn() }));

const release: LocalRelease = { schema: 1, version: "0.15.1-local.1", head: "a".repeat(40), upstream: "b".repeat(40), patches: [], migration: 900, postgresMajor: 17, architecture: "arm64", images: { backend: `sha256:${"a".repeat(64)}`, frontend: `sha256:${"b".repeat(64)}`, postgres: `sha256:${"c".repeat(64)}` } };
const instance = newInstance(release);
const workspacePath = "/local-workspace/issues";

beforeEach(async () => {
  vi.resetModules();
  vi.clearAllMocks();
  const { readFile } = await import("node:fs/promises");
  vi.mocked(readFile).mockResolvedValue(JSON.stringify(release));
  const { loadInstance } = await import("./config");
  vi.mocked(loadInstance).mockResolvedValue(instance);
  const { initializeBlankWorkspace } = await import("./initialize");
  vi.mocked(initializeBlankWorkspace).mockResolvedValue({ version: 1, workspaceId: "same-workspace", requestId: instance.id, status: "skipped", path: workspacePath });
});

afterEach(() => vi.restoreAllMocks());

describe("local shell recovery during backup", () => {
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
    expect(start).toHaveBeenCalledTimes(2);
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
