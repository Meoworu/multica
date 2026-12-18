// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { mkdtemp, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import * as filesystem from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawn } from "node:child_process";
import { loadInstance, newInstance, writePrivateJSON, type LocalRelease } from "./config";
import { LocalDocker } from "./docker";
import { LocalManager } from "./manager";
import { backup } from "./backup";
import { DirectoryGrants } from "./directory-grants";
import { DaemonSupervisor } from "./daemon-supervisor";
import { upgrade } from "./upgrade";
import { restore } from "./restore";

const release: LocalRelease = { schema: 1, version: "0.15.1-local.2", head: "a".repeat(40), upstream: "b".repeat(40), patches: ["a".repeat(40)], migration: 818, postgresMajor: 17, architecture: "arm64", images: { backend: `sha256:${"a".repeat(64)}`, frontend: `sha256:${"b".repeat(64)}`, postgres: `sha256:${"c".repeat(64)}` } };
vi.mock("node:fs/promises", async (importOriginal) => {
  const actual = await importOriginal<typeof import("node:fs/promises")>();
  return { ...actual, open: vi.fn(actual.open) };
});
const actualFilesystem = await vi.importActual<typeof import("node:fs/promises")>("node:fs/promises");
const directories: string[] = [];
afterEach(async () => { vi.restoreAllMocks(); vi.mocked(filesystem.open).mockImplementation(actualFilesystem.open); await Promise.all(directories.splice(0).map((path) => rm(path, { recursive: true, force: true }))); });

// The synthetic transport runs the real backup/restore orchestration against
// per-instance JSON records instead of Docker. No installed agent CLI is used.
async function fixture(failure?: "snapshot" | "preflight" | "restore") {
  const root = await mkdtemp(join(tmpdir(), "multica-upgrade-test-"));
  directories.push(root);
  const docker = new LocalDocker("/missing-test-docker", "test");
  const manager = new LocalManager(docker, join(root, "data"), "/missing-test-resources", newInstance({ ...release, version: "0.15.1-local.1", head: "d".repeat(40) }));
  vi.spyOn(manager, "servicesReady").mockResolvedValue(true);
  const previous = manager.instance;
  await mkdir(join(manager.directory, "uploads"), { recursive: true });
  await writePrivateJSON(join(manager.root, "instance.json"), previous);
  await writeFile(join(manager.directory, "records.json"), "[]");
  const writable = new Set([previous.id]);
  const starts: string[] = [];
  manager.state = "ready";
  const records = async () => JSON.parse(await readFile(join(manager.directory, "records.json"), "utf8")) as string[];
  const write = async (value: string) => {
    if (!writable.has(manager.instance.id)) return { accepted: false };
    const values = await records();
    await writePrivateJSON(join(manager.directory, "records.json"), [...values, value]);
    return { accepted: true };
  };
  vi.spyOn(manager, "compose").mockImplementation(async (args) => {
    if (args[0] === "stop") writable.delete(manager.instance.id);
    if (args[0] === "start") { starts.push(manager.instance.id); writable.add(manager.instance.id); }
    return "";
  });
  vi.spyOn(manager, "container").mockImplementation(async () => manager.instance.id);
  vi.spyOn(docker, "run").mockResolvedValue("");
  vi.spyOn(docker, "stream").mockImplementation((args) => {
    if (args.includes("pg_dump")) return spawn(process.execPath, ["-e", failure === "snapshot" ? "process.exit(1)" : "process.stdout.write(require('fs').readFileSync(process.argv[1]))", join(manager.directory, "records.json")], { stdio: ["pipe", "pipe", "pipe"] });
    if (!args.includes("pg_restore")) throw new Error("Unexpected synthetic transport");
    return spawn(process.execPath, ["-e", "let bytes=''; process.stdin.on('data',b=>bytes+=b); process.stdin.on('end',()=>{require('fs').writeFileSync(process.argv[1],bytes); process.exit(Number(process.argv[2]));});", join(manager.directory, "records.json"), failure === "restore" ? "1" : "0"], { stdio: ["pipe", "pipe", "pipe"] });
  });
  vi.spyOn(manager, "start").mockImplementation(async () => {
    starts.push(manager.instance.id);
    writable.add(manager.instance.id);
    manager.state = "ready";
  });
  let signal!: () => void;
  let resume!: () => void;
  const paused = new Promise<void>((resolve) => { signal = resolve; });
  const resumed = new Promise<void>((resolve) => { resume = resolve; });
  let preparations = 0;
  vi.spyOn(manager, "prepare").mockImplementation(async () => {
    // The second prepare occurs after the snapshot, in restore's preflight.
    if (++preparations === 2) {
      signal();
      await resumed;
      if (failure === "preflight") throw new Error("Synthetic preflight failure");
    }
  });
  return { manager, previous, starts, write, records, paused, resume, writable, destination: join(root, "snapshot.multicabackup") };
}

it.each(["in_place", "worktree"])("retains %s grants across upgrades but isolates restored instances", async mode => {
  const f = await fixture();
  const root = await filesystem.realpath(f.manager.root);
  const daemon = new DaemonSupervisor(root, "a".repeat(16), "/missing", async () => "return");
  const binding = { host: f.manager, cookies: [], workspaceId: "ws" };
  const scope = () => daemon["scope"](binding, "owner", "grants");
  const grants = () => new DirectoryGrants(join(root, "grants", scope()), "ws", "device");
  const original = daemon["scope"](binding, "owner");
  const resource = {
    id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", project_id: "project", workspace_id: "ws",
    resource_type: "local_directory",
    resource_ref: { local_path: root, daemon_id: "device", execution_mode: mode },
  };
  const target = { path: root, device: "device", workspace: "ws", project: "project", resource: resource.id, mode };
  const before = grants();
  await before.select(root);
  expect(await before.confirm(root, resource)).toBe(true);
  f.resume();
  for (const destination of [f.destination, f.destination + ".next"]) {
    await upgrade(f.manager, destination, release);
    f.manager.instance = await loadInstance(root, release);
    expect(daemon["scope"](binding, "owner")).not.toBe(original);
    expect(scope()).toBe(original);
    expect(daemon["scope"](binding, "other", "grants")).not.toBe(original);
    expect(daemon["scope"]({ ...binding, workspaceId: "other" }, "owner", "grants")).not.toBe(original);
    expect(await grants().authorize(resource, target)).toBe(true);
  }
  const upgraded = grants();
  await restore(f.manager, f.destination + ".next", release);
  f.manager.instance = await loadInstance(root, release);
  expect(scope()).not.toBe(original);
  await expect(grants().authorize(resource, target)).rejects.toMatchObject({ code: "ENOENT" });
  await upgraded.revoke(resource.id);
  await expect(before.authorize(resource, target)).rejects.toMatchObject({ code: "ENOENT" });
});

it("keeps upgrade writers paused from snapshot through durable activation without losing acknowledged records", async () => {
  const f = await fixture();
  expect(await f.write("acknowledged-before-snapshot")).toEqual({ accepted: true });
  const operation = f.manager.exclusive(() => upgrade(f.manager, f.destination, release));
  await f.paused;
  const attempts = await Promise.all([f.write("during-staging-a"), f.write("during-staging-b")]);
  f.resume();
  await operation;
  expect(attempts).toEqual([{ accepted: false }, { accepted: false }]);
  expect(f.starts).not.toContain(f.previous.id);
  expect(await f.records()).toEqual(["acknowledged-before-snapshot"]);
  expect(f.manager.instance.id).not.toBe(f.previous.id);
  expect(JSON.parse(await readFile(join(f.manager.root, "instance.json"), "utf8")).id).toBe(f.manager.instance.id);
  expect(await f.write("acknowledged-after-activation")).toEqual({ accepted: true });
  expect(await f.records()).toEqual(["acknowledged-before-snapshot", "acknowledged-after-activation"]);
});

it.each(["preflight", "restore"] as const)("resumes original writes after an upgrade %s failure", async (failure) => {
  const f = await fixture(failure);
  await f.write("original-record");
  const operation = f.manager.exclusive(() => upgrade(f.manager, f.destination, release)).then(() => null, (error: unknown) => error);
  await f.paused;
  const attempt = await f.write("during-failed-upgrade");
  f.resume();
  expect(await operation).toBeInstanceOf(Error);
  expect(attempt).toEqual({ accepted: false });
  expect(f.manager.instance.id).toBe(f.previous.id);
  expect(JSON.parse(await readFile(join(f.manager.root, "instance.json"), "utf8")).id).toBe(f.previous.id);
  expect(f.manager.state).toBe("ready");
  expect(await f.records()).toEqual(["original-record"]);
  expect(await f.write("after-rollback")).toEqual({ accepted: true });
  expect(await f.records()).toEqual(["original-record", "after-rollback"]);
});

it("resumes original writes when upgrade snapshot creation fails", async () => {
  const f = await fixture("snapshot");
  await f.write("retained");
  await expect(f.manager.exclusive(() => upgrade(f.manager, f.destination, release))).rejects.toThrow("backup failed");
  expect(f.manager.instance.id).toBe(f.previous.id);
  expect(f.manager.state).toBe("ready");
  expect(await f.write("after-snapshot-failure")).toEqual({ accepted: true });
  expect(await f.records()).toEqual(["retained", "after-snapshot-failure"]);
});

it("resumes writers after an independent backup", async () => {
  const f = await fixture();
  let ready!: (value: boolean) => void;
  vi.mocked(f.manager.servicesReady).mockImplementationOnce(() => new Promise((resolve) => { ready = resolve; }));
  await f.write("snapshot-record");
  const completion = backup(f.manager, f.destination);
  await vi.waitFor(() => expect(f.manager.servicesReady).toHaveBeenCalledOnce());
  expect(f.manager.state).toBe("maintenance");
  ready(true);
  await completion;
  expect(f.manager.state).toBe("ready");
  expect(await f.write("after-backup")).toEqual({ accepted: true });
  expect(JSON.parse(await readFile(join(f.destination, "database.dump"), "utf8"))).toEqual(["snapshot-record"]);
});

it.each(["before-rename", "after-rename"] as const)("persists rollback before accepting writes after an activation failure %s", async (point) => {
  const f = await fixture();
  await f.write("before-upgrade");
  const realOpen = actualFilesystem.open;
  let injected = false;
  vi.mocked(filesystem.open).mockImplementation(async (...args) => {
    if (point === "before-rename" && !injected && String(args[0]).startsWith(join(f.manager.root, "instance.json.")) && f.manager.instance.id !== f.previous.id) {
      injected = true;
      throw new Error("Synthetic activation file failure");
    }
    const handle = await realOpen(...args);
    if (String(args[0]) === f.manager.root) {
      const sync = handle.sync.bind(handle);
      vi.spyOn(handle, "sync").mockImplementation(async () => {
        const selected = JSON.parse(await readFile(join(f.manager.root, "instance.json"), "utf8"));
        if (point === "after-rename" && !injected && selected.id !== f.previous.id) {
          injected = true;
          throw Object.assign(new Error("Synthetic post-rename sync failure"), { code: "EIO" });
        }
        await sync();
      });
    }
    return handle;
  });
  const operation = f.manager.exclusive(() => upgrade(f.manager, f.destination, release)).then(() => null, (error: unknown) => error);
  await f.paused; f.resume();
  expect(await operation).toBeInstanceOf(Error);
  expect(injected).toBe(true);
  expect(f.manager.state).toBe("ready");
  expect(f.manager.needsRecovery).toBe(false);
  expect(await f.write("acknowledged-after-rollback")).toEqual({ accepted: true });
  await f.manager.stop();
  const restarted = await loadInstance(f.manager.root, release);
  expect(restarted).toEqual(f.previous);
  f.manager.instance = restarted;
  await f.manager.start();
  expect(await f.records()).toEqual(["before-upgrade", "acknowledged-after-rollback"]);
});

it("keeps recovery and restart stopped while directory durability cannot be confirmed", async () => {
  const f = await fixture();
  await f.write("retained-record");
  const realOpen = actualFilesystem.open;
  let fail = true;
  let stagedSelectionSeen = false;
  vi.mocked(filesystem.open).mockImplementation(async (...args) => {
    const handle = await realOpen(...args);
    if (String(args[0]) === f.manager.root) {
      const sync = handle.sync.bind(handle);
      vi.spyOn(handle, "sync").mockImplementation(async () => {
        const selected = JSON.parse(await readFile(join(f.manager.root, "instance.json"), "utf8"));
        stagedSelectionSeen ||= selected.id !== f.previous.id;
        if (fail && stagedSelectionSeen) throw Object.assign(new Error("Synthetic persistent directory sync failure"), { code: "EIO" });
        await sync();
      });
    }
    return handle;
  });
  const operation = f.manager.exclusive(() => upgrade(f.manager, f.destination, release)).then(() => null, (error: unknown) => error);
  await f.paused; f.resume();
  expect(await operation).toBeInstanceOf(Error);
  expect(stagedSelectionSeen).toBe(true);
  expect(f.manager.needsRecovery).toBe(true);
  expect(f.manager.state).toBe("error");
  expect(f.starts).not.toContain(f.previous.id);
  expect(await f.write("must-not-be-acknowledged")).toEqual({ accepted: false });
  // Bypass only the fixture's start stub: real Start must retry durable recovery
  // before opening any relays or starting Docker services.
  await expect(LocalManager.prototype.start.call(f.manager)).rejects.toThrow("remain stopped");
  await expect(loadInstance(f.manager.root, release)).rejects.toThrow("directory sync failure");
  fail = false;
  await f.manager.recoverSelection(f.previous);
  await f.manager.start();
  expect(await f.write("after-durable-recovery")).toEqual({ accepted: true });
  const restarted = await loadInstance(f.manager.root, release);
  expect(restarted).toEqual(f.previous);
  expect(await f.records()).toEqual(["retained-record", "after-durable-recovery"]);
});

it("does not initialize another identity when confirming an existing selection fails with ENOENT", async () => {
  const f = await fixture();
  const realOpen = actualFilesystem.open;
  vi.mocked(filesystem.open).mockImplementation(async (...args) => {
    const handle = await realOpen(...args);
    if (String(args[0]) === f.manager.root) vi.spyOn(handle, "sync").mockRejectedValue(Object.assign(new Error("Synthetic directory entry failure"), { code: "ENOENT" }));
    return handle;
  });
  await expect(loadInstance(f.manager.root, release)).rejects.toThrow("directory entry failure");
  expect(JSON.parse(await readFile(join(f.manager.root, "instance.json"), "utf8"))).toEqual(f.previous);
});

it("recovers the original data on cold start after selector sync and pre-rename rollback both fail", async () => {
  const f = await fixture();
  await f.write("in-old-backup");
  await backup(f.manager, f.destination);
  await f.write("acknowledged-after-backup");
  f.resume();
  const realOpen = actualFilesystem.open;
  let replacementSeen = false;
  let fault = true;
  vi.mocked(filesystem.open).mockImplementation(async (...args) => {
    if (fault && replacementSeen && String(args[0]).startsWith(join(f.manager.root, "instance.json."))) {
      throw Object.assign(new Error("Synthetic rollback create failure"), { code: "ENOSPC" });
    }
    const handle = await realOpen(...args);
    if (String(args[0]) === f.manager.root) {
      const sync = handle.sync.bind(handle);
      vi.spyOn(handle, "sync").mockImplementation(async () => {
        const selected = JSON.parse(await readFile(join(f.manager.root, "instance.json"), "utf8"));
        if (fault && !replacementSeen && selected.id !== f.previous.id) {
          replacementSeen = true;
          throw Object.assign(new Error("Synthetic selector sync failure"), { code: "EIO" });
        }
        await sync();
      });
    }
    return handle;
  });
  await expect(restore(f.manager, f.destination, release)).rejects.toThrow("remain stopped");
  expect(replacementSeen).toBe(true);
  expect(f.manager.needsRecovery).toBe(true);
  expect(await f.write("must-not-be-acknowledged")).toEqual({ accepted: false });
  const journal = JSON.parse(await readFile(join(f.manager.root, "activation.json"), "utf8"));
  expect(journal.selection).toBe("pending");
  expect(journal.previous.id).toBe(f.previous.id);
  expect(JSON.parse(await readFile(join(f.manager.root, "instance.json"), "utf8")).id).toBe(journal.candidate.id);
  await expect(loadInstance(f.manager.root, release)).rejects.toThrow("rollback create failure");
  fault = false;
  const loaded = await loadInstance(f.manager.root, release);
  const fresh = new LocalManager(f.manager.docker, f.manager.root, f.manager.resources, loaded);
  expect(fresh.needsRecovery).toBe(false);
  expect(fresh.instance).toEqual(f.previous);
  expect(JSON.parse(await readFile(join(fresh.directory, "records.json"), "utf8"))).toEqual(["in-old-backup", "acknowledged-after-backup"]);
  vi.spyOn(fresh, "start").mockImplementation(async () => { f.writable.add(fresh.instance.id); fresh.state = "ready"; });
  await fresh.start();
  expect(await f.write("after-cold-recovery")).toEqual({ accepted: true });
  expect(await loadInstance(fresh.root, release)).toEqual(f.previous);
  expect(await f.records()).toEqual(["in-old-backup", "acknowledged-after-backup", "after-cold-recovery"]);
});

it("finishes an already settled candidate decision instead of rolling it back on a later sync error", async () => {
  const f = await fixture();
  await f.write("backup-record");
  await backup(f.manager, f.destination);
  await f.write("original-newer-record");
  f.resume();
  const realOpen = actualFilesystem.open;
  let injected = false;
  vi.mocked(filesystem.open).mockImplementation(async (...args) => {
    const handle = await realOpen(...args);
    if (String(args[0]) === f.manager.root) {
      const sync = handle.sync.bind(handle);
      vi.spyOn(handle, "sync").mockImplementation(async () => {
        const journal = JSON.parse(await readFile(join(f.manager.root, "activation.json"), "utf8"));
        if (!injected && journal.selection === "candidate") { injected = true; throw new Error("Synthetic decision sync failure"); }
        await sync();
      });
    }
    return handle;
  });
  await restore(f.manager, f.destination, release);
  expect(injected).toBe(true);
  expect(f.manager.instance.id).not.toBe(f.previous.id);
  expect(await f.records()).toEqual(["backup-record"]);
  expect(await f.write("after-committed-restore")).toEqual({ accepted: true });
  expect(await loadInstance(f.manager.root, release)).toEqual(f.manager.instance);
  expect(await f.records()).toEqual(["backup-record", "after-committed-restore"]);
  expect(JSON.parse(await readFile(join(f.manager.root, "instances", f.previous.id, "records.json"), "utf8"))).toEqual(["backup-record", "original-newer-record"]);
});

it("preserves the selector and blocks startup when its activation journal is malformed", async () => {
  const f = await fixture();
  await writeFile(join(f.manager.root, "activation.json"), "{}");
  await expect(loadInstance(f.manager.root, release)).rejects.toThrow("activation recovery record");
  expect(JSON.parse(await readFile(join(f.manager.root, "instance.json"), "utf8"))).toEqual(f.previous);
});

it("imports a backup without selecting a blank instance", async () => {
  const f = await fixture();
  await f.write("imported");
  await backup(f.manager, f.destination, false);
  await rm(join(f.manager.root, "instance.json"));
  f.resume();
  await restore(f.manager, f.destination, release, { initial: true });
  expect(await f.records()).toEqual(["imported"]);
  expect((await loadInstance(f.manager.root, release)).id).toBe(f.manager.instance.id);
  await expect(readFile(join(f.manager.root, "activation.json"))).rejects.toMatchObject({code:"ENOENT"});
});

it("starts a stopped instance before taking the upgrade snapshot", async () => {
  const f = await fixture();
  await f.write("saved");
  await f.manager.stop();
  f.manager.state = "stopped";
  f.resume();
  await upgrade(f.manager, f.destination, release);
  expect(f.starts[0]).toBe(f.previous.id);
  expect(await f.records()).toEqual(["saved"]);
});

it("rejects backups inside a runtime directory through a symlink", async () => {
  const f = await fixture();
  const runtime = join(f.manager.root, "..", "runtime");
  await mkdir(runtime);
  const alias = join(f.manager.root, "..", "alias");
  await filesystem.symlink(runtime, alias);
  await expect(backup(f.manager, join(alias, "copy.multicabackup"))).rejects.toThrow("outside");
  expect(f.manager.state).toBe("ready");
});

it("keeps the previous service selected until an explicit upgrade", async () => {
  const {manager} = await fixture();
  const next = await loadInstance(manager.root,release);
  expect(next.release.head).toBe(manager.instance.release.head);
  expect(next.release.head).not.toBe(release.head);
});
