// Explicit opt-in runtime verification; never part of the default test command.
import { preflight } from "./local-preflight.mjs";
import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import filesystem from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";
import { mkdtemp, mkdir, readFile, readdir, rm, writeFile } from "node:fs/promises";
import { dirname, resolve, join } from "node:path";
import { pathToFileURL } from "node:url";
import { createServer } from "node:net";
import { spawn, execFileSync } from "node:child_process";
import { build } from "esbuild";

if (process.env.MULTICA_RUN_LOCAL_WORKBENCH_TEST !== "1") throw new Error("Set MULTICA_RUN_LOCAL_WORKBENCH_TEST=1 for this isolated Docker fixture");
const root = resolve(import.meta.dirname, "..");
await mkdir(join(root,".multica"), {recursive:true});
const scratch = await mkdtemp(join(root, ".multica/runtime-"));
await build({ stdin: { contents: `export * from './apps/desktop/src/main/local-workbench/daemon-supervisor.ts'; export * from './apps/desktop/src/main/local-workbench/config.ts'; export * from './apps/desktop/src/main/local-workbench/runtime.ts'; export * from './apps/desktop/src/main/local-workbench/disk-image.ts'; export * from './apps/desktop/src/main/local-workbench/runtime-manifest.ts'; export * from './apps/desktop/src/main/local-workbench/manager.ts'; export * from './apps/desktop/src/main/local-workbench/backup.ts'; export * from './apps/desktop/src/main/local-workbench/restore.ts'; export * from './apps/desktop/src/main/local-workbench/upgrade.ts'; export * from './apps/desktop/src/main/local-workbench/initialize.ts'; export * from './apps/desktop/src/main/local-workbench/uninstall.ts';`, resolveDir: root }, bundle: true, platform: "node", format: "esm", outfile: join(scratch, "runtime.mjs") });
const { DaemonSupervisor, verifyRuntime, diskImage, parseRelease, newInstance, loadInstance, writePrivateJSON, createRuntime, LocalManager, restore, upgrade, initializeBlankWorkspace, removeInstallation } = await import(pathToFileURL(join(scratch, "runtime.mjs")).href);
const resources = process.env.MULTICA_LOCAL_RESOURCES ? resolve(process.env.MULTICA_LOCAL_RESOURCES) : join(root, "apps/desktop/resources/local");
const data = join(scratch, "workbench-colima");
const tools = join(resources, "runtime");
const disk = await verifyRuntime(tools, execFileSync("/usr/bin/sw_vers", ["-productVersion"], { encoding: "utf8" }).trim());
const runtime = await createRuntime(scratch, tools);
const startVM = () => {
  const signal = new AbortController().signal;
  return runtime.start(() => diskImage(join(scratch, "runtime"), tools, disk, signal, console.log), signal, console.log);
};
try {
if (process.argv.includes("--preflight")) {
  const lock = JSON.parse(await readFile(join(root,"apps/desktop/build/local-runtime.lock.json"),"utf8"));
  await preflight(runtime, startVM, data, lock.postgres);
} else {
const release = parseRelease(JSON.parse(await readFile(join(resources, "release.json"), "utf8")));

const previous = process.env.MULTICA_LOCAL_PREVIOUS_RELEASE ? parseRelease(JSON.parse(await readFile(resolve(root, process.env.MULTICA_LOCAL_PREVIOUS_RELEASE), "utf8"))) : release;
const instance = newInstance(previous);
async function unusedPort() {
  const server = createServer();
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const port = server.address().port;
  await new Promise((resolve) => server.close(resolve));
  return port;
}
instance.webPort = await unusedPort(); instance.apiPort = await unusedPort();
assert.notEqual(instance.webPort, instance.apiPort);
await writePrivateJSON(join(data, "instance.json"), instance);
let manager = new LocalManager(await startVM(), data, resources, instance);
if (process.env.MULTICA_LOCAL_PREVIOUS_RELEASE) {
  assert.notEqual(previous.head, release.head, "Use a different previous release");
  assert.notDeepEqual(previous.images, release.images, "Use distinct image sets");
  const old = dirname(resolve(root, process.env.MULTICA_LOCAL_PREVIOUS_RELEASE));
  for (const [dir, version] of [[old, previous], [resources, release]]) {
    await filesystem.access(join(dir, "images.tar.gz"));
    await new LocalManager(manager.docker, data, dir, instance).prepare(version);
    for (const image of Object.values(version.images)) {
      assert.equal(await manager.docker.run(["image","inspect","--format","{{.Id}}",image]), image);
    }
  }
}
const projects = new Set([manager.project]);
let cookie = "";
let csrf = "";
let workspace;
let authCookies = [];
let removed = false;
async function fixtureSQL(sql) {
  return manager.docker.run(["exec", await manager.container("postgres"), "psql", "-U", "multica", "-d", "multica", "-v", "ON_ERROR_STOP=1", "-At", "-c", sql]);
}
async function login() {
  const headers = await manager.signIn();
  authCookies = headers;
  cookie = headers.map((header) => header.split(";")[0]).join("; ");
  const header = headers.find((value) => value.startsWith("multica_csrf_session=")) ?? headers.find((value) => value.startsWith("multica_csrf="));
  csrf = header?.split(";")[0].split("=").slice(1).join("=") ?? "";
}
async function api(path, method = "GET", body) {
  const response = await fetch(`${manager.apiURL}${path}`, {
    method, headers: { Cookie: cookie, Origin: manager.url, "X-CSRF-Token": csrf, ...(workspace ? { "X-Workspace-ID": workspace.id } : {}), ...(body instanceof FormData ? {} : { "Content-Type": "application/json" }) },
    body: body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body), signal: AbortSignal.timeout(30_000),
  });
  assert.ok(response.ok, `${method} ${path}: status ${response.status}: ${(await response.clone().text()).slice(0, 250)}`);
  return response;
}
try {
  await manager.start();
  const container = await manager.container("backend");
  await manager.start();
  assert.equal(await manager.container("backend"), container);
  assert.equal((await fetch(`${manager.apiURL}/auth/send-code`, { method: "POST", headers: { Origin: manager.url } })).status, 403);
  await login();
  assert.equal((await (await api("/api/me")).json()).email, "owner@local.invalid");
  const initialization = await initializeBlankWorkspace(manager, authCookies);
  assert.equal(initialization.status, "skipped");
  workspace = (await (await api("/api/workspaces")).json()).find((value) => value.id === initialization.workspaceId);
  assert.ok(workspace.id);
  if (!process.env.MULTICA_LOCAL_PREVIOUS_RELEASE) {
    // Constrain the real bundled daemon to a synthetic HOME and tool directory.
    const bin = join(scratch, "fake-tools");
    await mkdir(bin);
    await writeFile(join(bin,"codex"), "#!/bin/sh\necho 'codex-cli 0.120.0'\n", {mode:0o700});
    const wrapper = join(scratch,"fixture-cli");
    await writeFile(wrapper, `#!/bin/sh
set -eu
base=$(dirname "$0")
export HOME="$base" MULTICA_WORKBENCH_BIN="$base/fake-tools" PATH="$base/fake-tools:/usr/bin:/bin"
exec "$base/multica" "$@"
`, {mode:0o700});
    await filesystem.symlink(join(tools,"bin/multica"),join(scratch,"multica"));
    const daemon = new DaemonSupervisor(scratch,runtime.installationId,wrapper,async () => {throw new Error("Unexpected active task");});
    try {
      await daemon.connect(manager,authCookies,workspace.id);
      for (let n=0; n<50 && daemon.status.state !== "running"; n++) await new Promise(resolve => setTimeout(resolve,500));
      assert.equal(daemon.status.state,"running");
      assert.deepEqual(daemon.status.tools,["codex"]);
    } finally { assert.equal(await daemon.stop(),true); }
    console.log("PASS isolated daemon registration, claim gate and verified shutdown");
  }
  const issue = await (await api("/api/issues", "POST", { title: "Local persistence fixture" })).json();
  assert.ok(issue.id);
  const owner = (await (await api("/api/me")).json()).id;
  const agentId = randomUUID();
  const runId = randomUUID();
  for (const id of [owner, workspace.id, issue.id]) assert.match(id, /^[a-f0-9-]{36}$/i);
  // A historical terminal fixture cannot dispatch work or resolve a user-installed CLI.
  await fixtureSQL(`INSERT INTO agent (id,workspace_id,name,runtime_mode,owner_id) VALUES ('${agentId}','${workspace.id}','Historical fixture','local','${owner}'); INSERT INTO agent_task_queue (id,agent_id,issue_id,status,result,completed_at) VALUES ('${runId}','${agentId}','${issue.id}','completed','{"fixture":"preserved"}',now());`);
  const runSnapshot = await fixtureSQL(`SELECT row_to_json(t) FROM agent_task_queue t WHERE id='${runId}'`);
  await api(`/api/issues/${issue.id}/comments`, "POST", { content: "Local comment fixture" });
  await api(`/api/workspaces/${workspace.id}`, "PATCH", { settings: { local_runtime_fixture: true } });
  const form = new FormData();
  form.set("file", new Blob(["local attachment fixture\n"], { type: "text/plain" }), "fixture.txt");
  form.set("issue_id", issue.id);
  const attachment = await (await api("/api/upload-file", "POST", form)).json();
  assert.ok(attachment.id);
  const before = await (await api(`/api/attachments/${attachment.id}/content`)).text();
  assert.match(before, /local attachment fixture/);
  await manager.stop();
  await runtime.stop();
  assert.equal(await runtime.state(), "Stopped");
  await startVM();
  await manager.start(); await login();
  assert.equal((await (await api(`/api/issues/${issue.id}`)).json()).id, issue.id);
  assert.equal(await (await api(`/api/attachments/${attachment.id}/content`)).text(), before);
  assert.equal(await fixtureSQL(`SELECT row_to_json(t) FROM agent_task_queue t WHERE id='${runId}'`), runSnapshot);
  const archive = join(scratch, "fixture.multicabackup");
  const prepare = manager.prepare.bind(manager);
  let preparations = 0;
  manager.prepare = async (target) => {
    if (++preparations === 2) {
      assert.equal(manager.state, "maintenance");
      const accepted = await fetch(`${manager.apiURL}/api/issues`, {
        method: "POST", headers: { Cookie: cookie, Origin: manager.url, "X-CSRF-Token": csrf, "X-Workspace-ID": workspace.id, "Content-Type": "application/json" },
        body: JSON.stringify({ title: "Concurrent upgrade fixture" }), signal: AbortSignal.timeout(3_000),
      }).then((response) => response.ok, () => false);
      assert.equal(accepted, false, "Writers must remain unavailable after the upgrade snapshot");
    }
    await prepare(target);
  };
  try { await manager.exclusive(() => upgrade(manager, archive, release)); }
  finally { manager.prepare = prepare; }
  projects.add(manager.project);
  await login();
  assert.equal((await (await api(`/api/issues/${issue.id}`)).json()).id, issue.id);
  assert.equal(await (await api(`/api/attachments/${attachment.id}/content`)).text(), before);
  assert.equal((await (await api(`/api/workspaces/${workspace.id}`)).json()).settings.local_runtime_fixture, true);
  const comments = await (await api(`/api/issues/${issue.id}/comments`)).json();
  assert.ok(JSON.stringify(comments).includes("Local comment fixture"));
  assert.equal(manager.instance.release.head, release.head);
  assert.equal(await fixtureSQL(`SELECT row_to_json(t) FROM agent_task_queue t WHERE id='${runId}'`), runSnapshot);
  if (process.argv.includes("--upgrade-only")) {
    assert.notEqual(previous.head, release.head);
    assert.equal((await (await api("/api/me")).json()).id,owner);
    console.log(`PASS upgrade ${previous.head} -> ${release.head}, owner, workspace, issue, comments, attachment and task snapshot`);
  } else {
  const stream = manager.docker.stream.bind(manager.docker);
  const active = manager.instance.id;
  manager.docker.stream = (args) => args.includes("pg_restore") ? spawn(process.execPath, ["-e", "process.stdin.resume(); process.stdin.on('end',()=>process.exit(1))"], { stdio: ["pipe", "pipe", "pipe"] }) : stream(args);
  try { await assert.rejects(restore(manager, archive, release)); } finally { manager.docker.stream = stream; }
  assert.equal(manager.instance.id, active);
  assert.equal((await (await api(`/api/issues/${issue.id}`)).json()).id, issue.id);
  assert.deepEqual(await loadInstance(data, release), manager.instance);
  await api(`/api/issues/${issue.id}/comments`, "POST", { content: "Post rollback persistence fixture" });
  await manager.stop();
  manager.instance = await loadInstance(data, release);
  await manager.start(); await login();
  assert.ok(JSON.stringify(await (await api(`/api/issues/${issue.id}/comments`)).json()).includes("Post rollback persistence fixture"));
  const beforeFailedActivation = manager.instance.id;
  const realOpen = filesystem.open;
  let replacementSeen = false;
  filesystem.open = async (...args) => {
    if (replacementSeen && String(args[0]).startsWith(join(data, "instance.json."))) throw Object.assign(new Error("Synthetic rollback create failure"), { code: "ENOSPC" });
    const handle = await realOpen(...args);
    if (String(args[0]) === data) {
      const sync = handle.sync.bind(handle);
      handle.sync = async () => {
        const selected = JSON.parse(await readFile(join(data, "instance.json"), "utf8"));
        if (!replacementSeen && selected.id !== beforeFailedActivation) {
          replacementSeen = true;
          throw Object.assign(new Error("Synthetic activation directory failure"), { code: "EIO" });
        }
        await sync();
      };
    }
    return handle;
  };
  syncBuiltinESMExports();
  try {
    await assert.rejects(restore(manager, archive, release));
    assert.equal(replacementSeen, true);
    assert.equal(manager.needsRecovery, true);
    await assert.rejects(loadInstance(data, release));
  } finally { filesystem.open = realOpen; syncBuiltinESMExports(); }
  const recovered = await loadInstance(data, release);
  assert.equal(recovered.id, beforeFailedActivation);
  manager = new LocalManager(manager.docker, data, resources, recovered);
  assert.equal(manager.needsRecovery, false);
  await manager.start(); await login();
  assert.ok(JSON.stringify(await (await api(`/api/issues/${issue.id}/comments`)).json()).includes("Post rollback persistence fixture"));
  await api(`/api/issues/${issue.id}/comments`, "POST", { content: "Post cold recovery fixture" });
  await manager.stop();
  manager = new LocalManager(manager.docker, data, resources, await loadInstance(data, release));
  await manager.start(); await login();
  assert.ok(JSON.stringify(await (await api(`/api/issues/${issue.id}/comments`)).json()).includes("Post cold recovery fixture"));
  const original = manager.instance.id;
  const manifestPath = join(archive, "manifest.json");
  const validManifest = await readFile(manifestPath, "utf8");
  const manifest = JSON.parse(validManifest);
  manifest.files[0].sha256 = "0".repeat(64);
  await writeFile(manifestPath, JSON.stringify(manifest));
  await assert.rejects(restore(manager, archive, release));
  assert.equal(manager.instance.id, original);
  assert.equal((await (await api(`/api/issues/${issue.id}`)).json()).id, issue.id);
  if (process.env.MULTICA_LOCAL_CAPTURE === "1") {
    const { chromium } = await import("@playwright/test");
    const browser = await chromium.launch();
    try {
      const context = await browser.newContext({ viewport: { width: 1280, height: 860 } });
      const cookieValues = cookie.split("; ").map((pair) => { const index = pair.indexOf("="); return { name: pair.slice(0, index), value: pair.slice(index + 1), domain: "127.0.0.1", path: "/" }; });
      await context.addCookies(cookieValues);
      const outside = [];
      const requests = [];
      await context.route("**/*", (route) => {
        const url = new URL(route.request().url());
        requests.push({ scheme: url.protocol, host: url.hostname, port: url.port, path: url.pathname });
        if (![manager.url, manager.apiURL].includes(url.origin)) { outside.push(url.hostname); return route.abort(); }
        return route.continue();
      });
      const page = await context.newPage();
      page.on("websocket", (socket) => {
        const url = new URL(socket.url());
        requests.push({ scheme: url.protocol, host: url.hostname, port: url.port, path: url.pathname });
        if (url.hostname !== "127.0.0.1" || ![String(manager.instance.webPort), String(manager.instance.apiPort)].includes(url.port)) outside.push(url.hostname);
      });
      await page.goto(`${manager.url}/${workspace.slug}/issues`, { waitUntil: "domcontentloaded", timeout: 60_000 });
      await page.getByText("Local persistence fixture", { exact: true }).first().waitFor({ timeout: 60_000 });
      await page.evaluate((workspaceId) => new Promise((resolve, reject) => {
        const socket = new WebSocket(`ws://${location.host}/ws?workspace_id=${encodeURIComponent(workspaceId)}`);
        const timeout = setTimeout(() => { socket.close(); reject(new Error("Local WebSocket upgrade timed out")); }, 15_000);
        socket.onopen = () => { clearTimeout(timeout); socket.close(); resolve(true); };
        socket.onerror = () => { clearTimeout(timeout); reject(new Error("Local WebSocket upgrade failed")); };
      }), workspace.id);
      await page.screenshot({ path: join(root, ".multica/local-workbench.png"), fullPage: true });
      await writeFile(join(root, ".multica/local-network-capture.json"), JSON.stringify({ outside, requests }, null, 2));
      assert.deepEqual(outside, []);
    } finally { await browser.close(); }
  }
  await writeFile(manifestPath, validManifest);
  for (const operation of ["restore", "upgrade"]) for (const decision of ["pending", "candidate"]) {
    await manager.stop();
    const childArchive = operation === "restore" ? archive : join(scratch, `crash-${operation}-${decision}.multicabackup`);
    const child = spawn(process.execPath, [join(root, "e2e/local-workbench.crash-child.mjs"), join(scratch, "runtime.mjs"), data, resources, childArchive, operation, decision], { stdio: "inherit", env: process.env });
    const exit = await new Promise((resolve, reject) => {
      child.once("error", reject);
      child.once("exit", (code, signal) => signal ? reject(new Error(`Crash fixture signal ${signal}`)) : resolve(code));
    });
    assert.equal(exit, 86, "Child must exit at the real staged-health boundary");
    const journal = JSON.parse(await readFile(join(data, "activation.json"), "utf8"));
    assert.equal(journal.selection, decision);
    projects.add(`multica-local-${journal.previous.id}`);
    projects.add(`multica-local-${journal.candidate.id}`);
    const selected = decision === "candidate" ? journal.candidate : journal.previous;
    const other = decision === "candidate" ? journal.previous : journal.candidate;
    const count = async (instance) => (await manager.docker.run(["ps", "--quiet", "--filter", `label=com.docker.compose.project=multica-local-${instance.id}`])).trim().split("\n").filter(Boolean).length;
    assert.equal(await count(journal.candidate), 3);
    const cleanup = async (chosen, unselected) => {
      if (unselected) await new LocalManager(manager.docker, data, resources, chosen).stopInstance(unselected);
    };
    // A failed stop cannot settle the journal or expose a new host relay.
    const run = manager.docker.run.bind(manager.docker);
    manager.docker.run = async (args, timeout) => {
      if (args.includes(`multica-local-${other.id}`) && args.includes("stop")) throw new Error("Synthetic Docker stop failure");
      return run(args, timeout);
    };
    try { await assert.rejects(loadInstance(data, release, cleanup), /Synthetic Docker stop failure/); }
    finally { manager.docker.run = run; }
    assert.equal(JSON.parse(await readFile(join(data, "activation.json"), "utf8")).selection, decision);
    const recovered = await loadInstance(data, release, cleanup);
    assert.equal(recovered.id, selected.id);
    assert.equal(await count(other), 0);
    manager = new LocalManager(manager.docker, data, resources, recovered);
    await manager.start(); await login();
    assert.equal(await count(selected), 3);
    assert.equal(await count(other), 0);
    assert.equal((await (await api(`/api/issues/${issue.id}`)).json()).id, issue.id);
    assert.equal(await (await api(`/api/attachments/${attachment.id}/content`)).text(), before);
    assert.equal(await fixtureSQL(`SELECT row_to_json(t) FROM agent_task_queue t WHERE id='${runId}'`), runSnapshot);
    await manager.stop();
    assert.equal(await count(selected), 0);
    assert.equal(await count(other), 0);
    await readdir(join(data, "instances", selected.id, "postgres"));
    await readdir(join(data, "instances", other.id, "postgres"));
    // Repeated cold recovery is idempotent and keeps both datasets.
    assert.equal((await loadInstance(data, release, cleanup)).id, selected.id);
    await manager.start(); await login();
  }
  await removeInstallation(manager, "keep");
  assert.equal(JSON.parse(await readFile(join(data, "instance.json"), "utf8")).id, manager.instance.id);
  await manager.start(); await login();
  assert.equal((await (await api(`/api/issues/${issue.id}`)).json()).id, issue.id);
  await removeInstallation(manager, "delete");
  removed = true;
  await assert.rejects(readFile(join(data, "instance.json")));
  assert.ok(await readFile(manifestPath));
  console.log(`PASS: isolated startup, idempotency, private sign-in, blank initialization, core CRUD, attachment content, restart, continuously paused upgrade writers, backup/restore, staged-failure rollback, post-rollback writes across configuration reload, durable double-fault cold recovery, corrupt-backup preservation and keep/delete uninstall; source ${previous.head} -> ${release.head}`);
  }
} finally {
  try { if (!removed) await manager.stop(); } finally {
    projects.add(manager.project);
    if (!removed) for (const id of await readdir(join(data, "instances"))) if (/^[a-f0-9]{32}$/.test(id)) projects.add(`multica-local-${id}`);
    for (const project of removed ? [] : projects) {
      const current = manager.instance;
      manager.instance = { ...current, id: project.replace("multica-local-", "") };
      try { await manager.compose(["down"]); } finally { manager.instance = current; }
    }

  }
}
}
} finally {
  await runtime.remove();
  await rm(scratch, {recursive:true,force:true});
}
