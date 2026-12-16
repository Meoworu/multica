// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { mkdtemp, mkdir, readFile, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawn } from "node:child_process";
import { gzipSync } from "node:zlib";
import { createHash } from "node:crypto";
import { connect } from "node:net";
import { createServer as createHTTPServer } from "node:http";
import { beginActivation, commitActivation, newInstance, loadInstance, parseInstance, parseRelease, writePrivateJSON, type LocalRelease } from "./config";
import { LocalDocker } from "./docker";
import { LocalManager } from "./manager";
import { fileDigest, inspectBackup, safeBackupPath } from "./backup";
import { createLoopbackRelay } from "./relay";
import { optionalDownload, offlineDefaults, checkPublisherSource } from "./online";
import { initializeBlankWorkspace } from "./initialize";
import { removeInstallation } from "./uninstall";
import * as localHTTP from "./request";
import * as localRelay from "./relay";

const release: LocalRelease = { schema: 1, version: "0.15.1-local.1", head: "a".repeat(40), upstream: "b".repeat(40), patches: ["a".repeat(40)], migration: 900, postgresMajor: 17, architecture: "arm64", images: { backend: `sha256:${"a".repeat(64)}`, frontend: `sha256:${"b".repeat(64)}`, postgres: `sha256:${"c".repeat(64)}` } };
const directories: string[] = [];
async function temporary(): Promise<string> { const path = await mkdtemp(join(tmpdir(), "multica-local-test-")); directories.push(path); return path; }
afterEach(async () => { vi.unstubAllEnvs(); vi.unstubAllGlobals(); vi.restoreAllMocks(); await Promise.all(directories.splice(0).map((path) => rm(path, { recursive: true, force: true }))); });

describe("local instance configuration", () => {
  it("rejects mutable images, unsafe instance names, unsupported versions and equal ports", () => {
    expect(() => parseRelease({ ...release, images: { ...release.images, backend: "image:latest" } })).toThrow();
    expect(() => parseRelease({ ...release, architecture: "x64" })).toThrow();
    expect(() => parseInstance({ ...newInstance(release), id: "../../other" })).toThrow();
    expect(() => parseInstance({ ...newInstance(release), apiPort: 41300 })).toThrow();
  });
  it("persists one random identity and never overwrites invalid configuration", async () => {
    const root = await temporary();
    const first = await loadInstance(root, release);
    expect(await loadInstance(root, release)).toEqual(first);
    expect(newInstance(release).jwtSecret).not.toEqual(first.jwtSecret);
    await writeFile(join(root, "instance.json"), "broken");
    await expect(loadInstance(root, release)).rejects.toThrow();
    expect(await readFile(join(root, "instance.json"), "utf8")).toBe("broken");
  });
  it("rejects a remote Docker environment before looking up or executing a CLI", async () => {
    vi.stubEnv("DOCKER_HOST", "tcp://example.invalid:2375");
    const { runtimeEnv } = await import("./runtime");
    expect(runtimeEnv("/private/mock", "/bundle")).not.toHaveProperty("DOCKER_HOST");
  });
  it("serializes maintenance and leaves the lock usable after failure", async () => {
    const manager = new LocalManager(new LocalDocker("/missing-test-docker", "test"), await temporary(), "/missing-test-resources", newInstance(release));
    let finish!: () => void;
    const pending = manager.exclusive(() => new Promise<void>((resolve) => { finish = resolve; }));
    await expect(manager.exclusive(async () => {})).rejects.toThrow("Another");
    finish(); await pending;
    await expect(manager.exclusive(() => { throw new Error("fixture"); })).rejects.toThrow("fixture");
    await expect(manager.exclusive(async () => "ready")).resolves.toBe("ready");
  });
  it("rechecks health on Start / Retry and recreates services when a ready instance has stopped", async () => {
    const manager = new LocalManager(new LocalDocker("/missing-test-docker", "test"), await temporary(), "/missing-test-resources", newInstance(release));
    manager.state = "ready";
    const request = vi.spyOn(localHTTP, "localRequest").mockResolvedValue(Response.json({}));
    const prepare = vi.spyOn(manager, "prepare").mockResolvedValue(undefined);
    const compose = vi.spyOn(manager, "compose").mockResolvedValue("");
    vi.spyOn(manager, "container").mockResolvedValue("synthetic-container");
    const close = vi.fn(async () => {});
    const relay = vi.spyOn(localRelay, "createLoopbackRelay").mockImplementation(async ({ port }) => ({ port, close }));
    await manager.start();
    expect(request).toHaveBeenCalledTimes(2);
    expect(prepare).not.toHaveBeenCalled();
    request.mockRejectedValueOnce(new Error("Synthetic container stopped"));
    await manager.start();
    expect(manager.state).toBe("ready");
    expect(prepare).toHaveBeenCalledTimes(1);
    expect(compose).toHaveBeenCalledWith(["up", "--detach", "--pull", "never", "--no-build"], 180_000, manager.instance, undefined);
    expect(relay).toHaveBeenCalledTimes(2);
    await manager.stop();
    expect(close).toHaveBeenCalledTimes(2);
  });
});

describe("backup preflight", () => {
  it("rejects traversal, arbitrary files and alternate path separators", () => {
    for (const path of ["../config.json", "/database.dump", "uploads/../config.json", "uploads\\other", "uploads//other", "postgres/data", "uploads/a\0b"]) expect(() => safeBackupPath(path)).toThrow();
  });
  it("verifies manifests and rejects changed data, duplicate paths and symlinks", async () => {
    const root = await temporary();
    await mkdir(join(root, "uploads"));
    await writeFile(join(root, "database.dump"), "synthetic database fixture");
    await writePrivateJSON(join(root, "config.json"), newInstance(release));
    const files: { path: string; size: number; sha256: string }[] = [];
    for (const path of ["database.dump", "config.json"]) { const bytes = await readFile(join(root, path)); files.push({ path, size: bytes.length, sha256: await fileDigest(join(root, path)) }); }
    await writePrivateJSON(join(root, "manifest.json"), { schema: 1, release, files });
    expect((await inspectBackup(root)).files).toHaveLength(2);
    await writePrivateJSON(join(root, "manifest.json"), { schema: 1, release, files: [...files, files[0]] });
    await expect(inspectBackup(root)).rejects.toThrow("Invalid backup entry");
    await writePrivateJSON(join(root, "manifest.json"), { schema: 1, release, files });
    await rm(join(root, "database.dump"));
    await symlink(join(root, "config.json"), join(root, "database.dump"));
    await expect(inspectBackup(root)).rejects.toThrow("link");
    await rm(join(root, "database.dump")); await writeFile(join(root, "database.dump"), "tampered");
    await expect(inspectBackup(root)).rejects.toThrow("checksum");
  });
});

describe("loopback relay", () => {
  it("passes streaming bytes after a valid upgrade and refuses cross-origin requests", async () => {
    const stream = vi.fn(() => spawn(process.execPath, ["-e", "process.stdin.pipe(process.stdout)"], { stdio: ["pipe", "pipe", "pipe"] }));
    const relay = await createLoopbackRelay({ port: 0, webPort: 41300, target: "api", container: "synthetic-container", docker: { stream } });
    try {
      const request = async (input: Buffer) => await new Promise<Buffer>((resolve, reject) => {
        const client = connect(relay.port, "127.0.0.1", () => client.write(input));
        client.on("error", reject); client.setTimeout(3000, () => { client.destroy(); reject(new Error("fixture timed out")); });
        const chunks: Buffer[] = [];
        client.on("data", (chunk) => { chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk)); if (Buffer.concat(chunks).length >= input.length || Buffer.concat(chunks).includes(Buffer.from("403 Forbidden"))) { client.destroy(); resolve(Buffer.concat(chunks)); } });
      });
      const payload = Buffer.concat([Buffer.from(`GET /ws HTTP/1.1\r\nHost: 127.0.0.1:${relay.port}\r\nOrigin: http://127.0.0.1:41300\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n`), Buffer.from([0x82, 0x03, 0, 1, 255])]);
      expect(await request(payload)).toEqual(payload);
      expect(stream).toHaveBeenCalledWith(["exec", "-i", "synthetic-container", "/app/local_workbench", "relay", "api"]);
      expect((await request(Buffer.from(`POST /auth/verify-code HTTP/1.1\r\nHost: 127.0.0.1:${relay.port}\r\nOrigin: https://example.invalid\r\n\r\n`))).toString()).toContain("403 Forbidden");
      expect(stream).toHaveBeenCalledTimes(1);
    } finally { await relay.close(); }
  });
});

it("keeps independent network controls off and makes no disabled download request", async () => {
  const fetcher = vi.fn(); vi.stubGlobal("fetch", fetcher);
  expect(offlineDefaults).toEqual({ updateChecks: false, resourceDownloads: false });
  expect(await optionalDownload(false, "https://example.invalid/resource", "a".repeat(64))).toBeUndefined();
  expect(fetcher).not.toHaveBeenCalled();
  await expect(optionalDownload(true, "https://example.invalid/resource?business=data", "a".repeat(64))).rejects.toThrow("Invalid");
  expect(fetcher).not.toHaveBeenCalled();
});

it("keeps publisher update and resource requests independent with a synthetic pinned source", async () => {
  const root = await temporary();
  const resources = await temporary();
  const payload = "synthetic publisher metadata";
  const sha256 = createHash("sha256").update(payload).digest("hex");
  await writePrivateJSON(join(resources, "optional-sources.json"), {
    update: { url: "https://example.invalid/update.json", sha256 },
    resources: { url: "https://example.invalid/resource.json", sha256 },
  });
  const fetcher = vi.fn<typeof fetch>(async () => new Response(payload));
  vi.stubGlobal("fetch", fetcher);
  for (const kind of ["update", "resources"] as const) await checkPublisherSource(root, kind, offlineDefaults, resources);
  expect(fetcher).not.toHaveBeenCalled();
  await checkPublisherSource(root, "update", { updateChecks: true, resourceDownloads: false }, resources);
  await checkPublisherSource(root, "resources", { updateChecks: true, resourceDownloads: false }, resources);
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(String(fetcher.mock.calls[0][0])).toBe("https://example.invalid/update.json");
  fetcher.mockClear();
  await checkPublisherSource(root, "update", { updateChecks: false, resourceDownloads: true }, resources);
  await checkPublisherSource(root, "resources", { updateChecks: false, resourceDownloads: true }, resources);
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(String(fetcher.mock.calls[0][0])).toBe("https://example.invalid/resource.json");
  expect(await readFile(join(root, "downloads", sha256), "utf8")).toBe(payload);
});

it("initializes a blank workspace idempotently without runtime or template installation", async () => {
  const manager = new LocalManager(new LocalDocker("/missing-test-docker", "test"), await temporary(), "/missing-test-resources", newInstance(release));
  const workspace = { id: "00000000-0000-4000-8000-000000000001", slug: "local-fixture", name: "Fixture", created_at: "2026-01-01T00:00:00Z" };
  const requests: string[] = [];
  let created = false;
  vi.spyOn(localHTTP, "localRequest").mockImplementation(async (url, options = {}) => {
    requests.push(`${options.method} ${new URL(url).pathname}`);
    if (new URL(url).pathname === "/api/workspaces" && options.method === "GET") return Response.json(created ? [workspace] : []);
    if (options.method === "POST" && new URL(url).pathname === "/api/workspaces") { created = true; return Response.json(workspace, { status: 201 }); }
    return Response.json({});
  });
  const first = await initializeBlankWorkspace(manager, []);
  expect(await initializeBlankWorkspace(manager, [])).toEqual(first);
  expect(first).toMatchObject({ version: 1, workspaceId: workspace.id, status: "skipped", path: "/local-fixture/issues" });
  expect(requests.filter((request) => request === "POST /api/workspaces")).toHaveLength(1);
  await expect(initializeBlankWorkspace(manager, [], "unsupported-template")).rejects.toThrow("blank");
});

it("does not create another workspace when a list response is malformed", async () => {
  const manager = new LocalManager(new LocalDocker("/missing-test-docker", "test"), await temporary(), "/missing-test-resources", newInstance(release));
  const fetcher = vi.spyOn(localHTTP, "localRequest").mockImplementation(async () => Response.json({ unexpected: true }));
  await expect(initializeBlankWorkspace(manager, [])).rejects.toThrow("without creating another");
  expect(fetcher).toHaveBeenCalledTimes(1);
});

it("keeps the selected accessible workspace across recovery and falls back when access is gone", async () => {
  const manager = new LocalManager(new LocalDocker("/missing-test-docker", "test"), await temporary(), "/missing-test-resources", newInstance(release));
  const first = { id: "00000000-0000-4000-8000-000000000001", slug: "first", name: "First", created_at: "2026-01-01T00:00:00Z" };
  const second = { ...first, id: "00000000-0000-4000-8000-000000000002", slug: "second", name: "Second" };
  const fetcher = vi.spyOn(localHTTP, "localRequest").mockImplementation(async (url) => new URL(url).pathname === "/api/workspaces" ? Response.json([first, second]) : Response.json({}));
  expect(await initializeBlankWorkspace(manager, [], undefined, second.slug)).toMatchObject({ workspaceId: second.id, path: "/second/issues" });
  expect(await initializeBlankWorkspace(manager, [], undefined, first.slug)).toMatchObject({ workspaceId: first.id, path: "/first/issues" });
  expect(await initializeBlankWorkspace(manager, [], undefined, "removed-workspace")).toMatchObject({ workspaceId: first.id, path: "/first/issues" });
  expect(fetcher.mock.calls.filter(([url, options]) => new URL(url).pathname === "/api/workspaces" && options?.method === "POST")).toHaveLength(0);
});

it("keeps bootstrap credentials on loopback and does not follow an external redirect", async () => {
  vi.stubEnv("HTTP_PROXY", "http://example.invalid:8080");
  let requests = 0;
  const server = createHTTPServer((_request, response) => { requests++; response.writeHead(302, { Location: "https://example.invalid" }); response.end(); });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    const port = (server.address() as { port: number }).port;
    expect((await localHTTP.localRequest(`http://127.0.0.1:${port}/`)).status).toBe(302);
    expect(requests).toBe(1);
    await expect(localHTTP.localRequest("https://example.invalid/")).rejects.toThrow("Only local");
  } finally { await new Promise<void>((resolve) => server.close(() => resolve())); }
});

it("keeps data by default and deletes only instance-owned Docker resources after an explicit delete choice", async () => {
  const root = await temporary();
  const instance = newInstance(release);
  await mkdir(join(root, "instances", instance.id), { recursive: true });
  await writePrivateJSON(join(root, "instance.json"), instance);
  const docker = new LocalDocker("/missing-test-docker", "test");
  const run = vi.spyOn(docker, "run").mockResolvedValue("");
  const manager = new LocalManager(docker, root, "/missing-test-resources", instance);
  vi.spyOn(manager, "stop").mockResolvedValue(undefined);
  await removeInstallation(manager, "keep");
  expect(JSON.parse(await readFile(join(root, "instance.json"), "utf8"))).toEqual(instance);
  expect(run).not.toHaveBeenCalled();
  await removeInstallation(manager, "delete");
  await expect(readFile(join(root, "instance.json"))).rejects.toThrow();
  for (const args of run.mock.calls) expect(args[0]).toContain(`label=com.docker.compose.project=multica-local-${instance.id}`);
});


describe("activation service recovery", () => {
  it.each([false, true])("stops the unselected project before settling a committed=%s activation", async (committed) => {
    const root = await temporary();
    const previous = await loadInstance(root, release);
    const candidate = newInstance(release);
    await beginActivation(root, previous, candidate);
    if (committed) await commitActivation(root, candidate);
    const docker = new LocalDocker("/missing-test-docker", "test");
    const selected = committed ? candidate : previous;
    const unselected = committed ? previous : candidate;
    const calls: string[][] = [];
    vi.spyOn(docker, "run").mockImplementation(async (args) => { calls.push(args); return ""; });
    const loaded = await loadInstance(root, release, async (chosen, other) => {
      expect(chosen.id).toBe(selected.id);
      expect(other?.id).toBe(unselected.id);
      const journal = JSON.parse(await readFile(join(root, "activation.json"), "utf8"));
      expect(journal.selection).toBe(committed ? "candidate" : "pending");
      await new LocalManager(docker, root, "/missing-test-resources", chosen).stopInstance(other!);
    });
    expect(loaded.id).toBe(selected.id);
    expect(calls).toHaveLength(2);
    expect(calls.every((args) => args.includes(`multica-local-${unselected.id}`))).toBe(true);
    expect(calls[1]).toContain("running");
    const manager = new LocalManager(docker, root, "/missing-test-resources", loaded);
    calls.length = 0;
    await manager.stop();
    expect(new Set(calls.map((args) => args[args.indexOf("--project-name") + 1]))).toEqual(new Set([`multica-local-${previous.id}`, `multica-local-${candidate.id}`]));
    expect(manager.state).toBe("stopped");
  });

  it("retains pending recovery on stop failure and on a still-running container, then retries", async () => {
    const root = await temporary();
    const previous = await loadInstance(root, release);
    const candidate = newInstance(release);
    await beginActivation(root, previous, candidate);
    const docker = new LocalDocker("/missing-test-docker", "test");
    const run = vi.spyOn(docker, "run").mockRejectedValue(new Error("Docker unavailable"));
    const recover = () => loadInstance(root, release, async (chosen, other) => {
      await new LocalManager(docker, root, "/missing-test-resources", chosen).stopInstance(other!);
    });
    await expect(recover()).rejects.toThrow("Docker unavailable");
    run.mockImplementation(async (args) => args.includes("ps") ? "a".repeat(64) : "");
    await expect(recover()).rejects.toThrow("still running");
    expect(JSON.parse(await readFile(join(root, "activation.json"), "utf8")).selection).toBe("pending");
    run.mockResolvedValue("");
    expect((await recover()).id).toBe(previous.id);
    expect(JSON.parse(await readFile(join(root, "activation.json"), "utf8")).selection).toBe("previous");
  });
});

it("reuses the pending owner code after a dropped request and discards it after success", async () => {
  const docker = new LocalDocker("/missing-test-docker", "test");
  const manager = new LocalManager(docker, await temporary(), "/missing-test-resources", newInstance(release));
  manager.state = "ready";
  vi.spyOn(manager, "container").mockResolvedValue("backend");
  const issue = vi.spyOn(docker, "run").mockResolvedValueOnce('{"code":"123456"}').mockResolvedValueOnce('{"code":"654321"}');
  const verify = vi.spyOn(localHTTP, "localRequest").mockRejectedValueOnce(new Error("Dropped request")).mockResolvedValue(new Response());
  await expect(manager.signIn()).rejects.toThrow("Dropped request");
  await manager.signIn();
  expect(issue).toHaveBeenCalledOnce();
  expect(verify.mock.calls[1][1]?.body).toBe(verify.mock.calls[0][1]?.body);
  await manager.signIn();
  expect(issue).toHaveBeenCalledTimes(2);
  expect(verify.mock.calls[2][1]?.body).toContain("654321");
});

it("does not allow services to restart ahead of instance recovery",async()=>{
  const yaml=await readFile(new URL("../../../../../deploy/local/compose.yml",import.meta.url),"utf8");
  expect(yaml.match(/restart: "no"/g)).toHaveLength(3);
  expect(yaml).toContain("internal: true");
});

it("forwards cancellation to an in-flight compose up", async () => {
  const docker = new LocalDocker("/missing", "fixture");
  const manager = new LocalManager(docker, await temporary(), "/missing", newInstance(release));
  const controller = new AbortController();
  vi.spyOn(manager, "prepare").mockResolvedValue();
  vi.spyOn(localRelay, "createLoopbackRelay").mockResolvedValue({port: 0, close: async () => {}});
  const run = vi.spyOn(docker, "run").mockImplementation(async () => {
    controller.abort();
    throw new Error("cancelled");
  });
  await expect(manager.start({signal: controller.signal})).rejects.toThrow("cancelled");
  expect(run.mock.calls[0][2]).toBe(controller.signal);
});

it("reaps a stalled image loader after it has consumed the archive", async () => {
  const root = await temporary();
  await writeFile(join(root, "images.tar.gz"), gzipSync("fixture"));
  const docker = new LocalDocker("/missing", "fixture");
  const manager = new LocalManager(docker, root, root, newInstance(release));
  const controller = new AbortController();
  vi.spyOn(docker, "run").mockRejectedValue(new Error("not cached"));
  const child = spawn(process.execPath, ["-e", "process.stdin.resume();setInterval(()=>{},1000)"]);
  vi.spyOn(docker, "stream").mockReturnValue(child);
  child.stdin.once("finish", () => setImmediate(() => controller.abort()));
  const fallback = setTimeout(() => child.kill("SIGKILL"), 4_000);
  try {
    await expect(manager.prepare(release, controller.signal)).rejects.toMatchObject({name:"AbortError"});
    expect(child.signalCode).toBe("SIGTERM");
  } finally { clearTimeout(fallback); if (!child.signalCode) child.kill(); }
});

it("exposes only the selected installation and service versions", async () => {
  const { serviceSnapshot, newInstance } = await import("./config");
  const instance = newInstance(release);
  expect(serviceSnapshot("owner", instance, { ...release, version: "next", head: "f".repeat(40) })).toEqual({
    installationId: "owner", instanceId: instance.id, bundledVersion: "next",
    serviceVersion: release.version, matchesBundle: false,
  });
});

it("bounds the service health check independently of disk preparation", async () => {
  const manager = new LocalManager(new LocalDocker("missing", "test", {}), await temporary(), "", newInstance(release));
  const now = vi.spyOn(Date, "now").mockReturnValueOnce(0).mockReturnValue(180_000);
  try { await expect(manager.waitForServices()).rejects.toThrow("timed out"); }
  finally { now.mockRestore(); }
});
