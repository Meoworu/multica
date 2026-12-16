import { execFile, spawn, type ChildProcess } from "node:child_process";
import { createHash } from "node:crypto";
import { readFile, readdir, rm } from "node:fs/promises";
import { DirectoryGrants, resourceSchema } from "./directory-grants";
import { join } from "node:path";
import { createInterface } from "node:readline";
import type { Duplex } from "node:stream";
import { setTimeout as wait } from "node:timers/promises";
import { promisify } from "node:util";
import { z } from "zod";
import { writePrivateJSON } from "./config";
import type { LocalManager } from "./manager";
import { exists } from "./installation";
import { localRequest } from "./request";
import { localProfile, type LocalProfile } from "./daemon-profile";
import { issueSession, revokeSession, sessionHeaders } from "./daemon-session";

const snapshot = z.object({
  generation: z.number(), connected: z.boolean(), paused: z.boolean(),
  claims: z.number(), active: z.number(), tasks: z.record(z.string(), z.string()),
});
type Snapshot = z.infer<typeof snapshot>;
type Binding = { host: LocalManager; cookies: string[]; workspaceId: string };
type Session = Awaited<ReturnType<typeof issueSession>>;
export type Decision = (tasks: Record<string, string>) => Promise<"wait" | "cancel" | "return">;

function timed<T>(operation: Promise<T>, ms: number) {
  let timer: NodeJS.Timeout;
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error("Local daemon timed out")), ms);
  });
  return Promise.race([operation, timeout]).finally(() => clearTimeout(timer));
}

function control(child: ChildProcess) {
  const socket = child.stdio[3] as Duplex;
  const lines = createInterface({ input: socket });
  socket.on("error", () => lines.close());
  const messages = lines[Symbol.asyncIterator]();
  return async (action: string, generation?: number): Promise<Snapshot> => {
    if (!socket.writable) throw new Error("Local daemon unavailable");
    socket.write(JSON.stringify({ action, generation }) + "\n");
    const line = await timed(messages.next(), 5000).catch(error => { socket.destroy(); throw error; });
    if (line.done) throw new Error("Local daemon disconnected");
    return snapshot.parse(JSON.parse(line.value));
  };
}

async function bootSession() {
  if (process.platform !== "darwin") return undefined;
  const output = await promisify(execFile)("/usr/sbin/sysctl", ["-n", "kern.bootsessionuuid"],
    { timeout: 2000 }).catch(() => undefined);
  return z.string().uuid().safeParse(output?.stdout.trim()).data?.toLowerCase();
}

// A dead PID alone does not prove that descendants stopped writing. Only a
// verified reboot can retire an interrupted process tree without its final ack.
export async function verifyPreviousShutdown(dir: string, boot = bootSession) {
  const marker = join(dir, "daemon.shutdown.json");
  const pidFile = join(dir, "daemon.pid");
  const pid = await exists(pidFile) ? (await readFile(pidFile, "utf8")).trim() : undefined;
  const record = await exists(marker) ? z.object({
    pid: z.number().int().positive(), cleanup_confirmed: z.boolean(), boot_session: z.string().uuid().optional(),
  }).parse(JSON.parse(await readFile(marker, "utf8"))) : undefined;
  if (pid === undefined && (!record || record.cleanup_confirmed)) return;
  const current = record?.boot_session && await boot();
  if (!current || !record?.boot_session || current === record.boot_session.toLowerCase() ||
      (pid !== undefined && String(record.pid) !== pid)) {
    throw new Error("Previous cleanup not confirmed. Restart your Mac and retry. If this persists, check Diagnostics.");
  }
  if (pid !== undefined) await rm(pidFile);
  await writePrivateJSON(marker, { ...record, cleanup_confirmed: true });
}

export function canRetryLocalIssue(record: { Runtime: string; Dispatch: string }, response: unknown) {
  const remote = z.object({
    runtime_id: z.literal(record.Runtime), dispatched_at: z.literal(record.Dispatch),
    status: z.literal("failed"), issue_linked: z.literal(true),
  });
  return remote.safeParse(response).success;
}

export class DaemonSupervisor {
  private binding?: Binding;
  grants?: DirectoryGrants;
  private async authorize(line: string, child: ChildProcess) {
    const target = z.object({workspace:z.string(), device:z.string(), project:z.string().uuid(), resource:z.string().uuid(), path:z.string(), mode:z.string()}).parse(JSON.parse(line));
    const {binding, grants, session} = this;
    if (!binding || !grants || !session || this.process?.child !== child || binding.workspaceId !== target.workspace) return false;
    const response = await localRequest(binding.host.apiURL + "/api/projects/" + target.project + "/resources", {
      headers: { Authorization: "Bearer " + session.token, "X-Workspace-ID": binding.workspaceId },
    });
    if (!response.ok) return false;
    const resources = z.object({resources: z.array(z.unknown())}).parse(await response.json()).resources;
    const live = resources.find(r => resourceSchema.safeParse(r).data?.id === target.resource);
    return await grants.authorize(live,target) && this.grants === grants && this.process?.child === child;
  }
  async confirm(value: unknown) {
    const { project, path, mode } = z.object({ project: z.string().uuid(), path: z.string(), mode: z.enum(["in_place", "worktree"]) }).parse(value);
    const grants = this.grants;
    if (!grants || !this.binding || !this.session) return false;
    const response = await localRequest(this.binding.host.apiURL + "/api/projects/" + project + "/resources", {
      headers: { Authorization: "Bearer " + this.session.token, "X-Workspace-ID": this.binding.workspaceId },
    });
    if (!response.ok || this.grants !== grants) return false;
    const resources = z.object({resources: z.array(z.unknown())}).parse(await response.json()).resources;
    const matches = resources.map(r => resourceSchema.safeParse(r).data).filter(r =>
      r && (r.resource_ref.execution_mode ?? "in_place") === mode && r.project_id === project && r.resource_ref.daemon_id === this.profile?.daemonId && r.resource_ref.local_path === path);
    if (matches.length !== 1 || this.grants !== grants) return false;
    return grants.confirm(path, matches[0]);
  }
  private profile?: LocalProfile;
  private session?: Session;
  private revocationFile?: string;
  private process?: { child: ChildProcess; done: Promise<void>; command: ReturnType<typeof control> };
  private serial = Promise.resolve();
  private timer?: NodeJS.Timeout;
  private tools: string[] = [];
  private state = "starting";
  private scanning?: Promise<void>;
  private generation = 0;
  private enabled = false;
  private executions?: string;

  async reviewTasks(confirm: (id:string, phase:string, eligible:boolean) => Promise<boolean>) {
    const {binding,session,executions,generation} = this;
    if (!binding || !session || !executions || !await exists(executions)) return 0;
    let count = 0;
    for (const file of await readdir(executions)) {
      if (!/^[a-f0-9]{64}\.json$/.test(file)) continue;
      const record = z.object({ID:z.string().uuid(),Workspace:z.literal(binding.workspaceId),Phase:z.enum(["confirmed","interrupted","running","pending"]),Runtime:z.string(),Dispatch:z.string(),Target:z.string()})
        .parse(JSON.parse(await readFile(join(executions,file),"utf8")));
      if (record.Phase === "confirmed" || createHash("sha256").update(record.ID).digest("hex")+".json" !== file) continue;
      const url = binding.host.apiURL + "/api/daemon/tasks/"+record.ID+"/status?workbench=1";
      const check = async () => {
        const response = await localRequest(url,{headers:{Authorization:"Bearer "+session.token}});
        if (!response.ok) return false;
        return canRetryLocalIssue(record, await response.json());
      };
      const eligible = record.Phase === "interrupted" && await check();
      count++;
      if (!await confirm(record.ID,record.Phase,eligible) || !eligible) continue;
      await session.verify();
      if (!await check() || generation !== this.generation || !this.enabled || this.state !== "running")
        throw new Error("Task state changed. Review before retrying.");
      const result = await localRequest(binding.host.apiURL+"/api/tasks/"+record.ID+"/rerun", {
        method:"POST", headers:{...sessionHeaders(binding.host,binding.cookies),"X-Workspace-ID":binding.workspaceId},
        body: JSON.stringify({fresh:true}),
      });
      if (!result.ok) throw new Error("Cannot retry this task. Review it in the workspace.");
      await writePrivateJSON(join(executions,file),{...record,Phase:"confirmed"});
    }
    return count;
  }

  constructor(private base: string, private installationId: string, private cli: string, private decide: Decision, private development = false) {}
  get status() {
    return { state: this.state, daemonId: this.profile?.daemonId, deviceName: this.profile?.deviceName,
      tools: this.tools, workspaceId: this.binding?.workspaceId };
  }
  private queue<T>(fn: () => Promise<T>) {
    const result = this.serial.then(fn);
    this.serial = result.then(() => {}, () => { this.state = "disconnected"; });
    return result;
  }

  connect(host: LocalManager, cookies: string[], workspaceId: string) {
    return this.queue(async () => {
      if (this.binding?.host === host) this.binding.cookies = cookies;
      if (this.binding?.workspaceId === workspaceId && this.binding.host === host && this.process && this.state === "running") {
        await this.session?.verify();
        return;
      }
      if (!await this.closeCurrent()) throw new Error("Workspace switch cancelled");
      this.binding = { host, cookies, workspaceId };
      try {
        await this.launch();
      } catch (error) {
        this.binding = undefined;
        throw error;
      }
    });
  }

  rescan(workspaceId: string) {
    this.scanning ??= this.queue(async () => {
      if (this.binding?.workspaceId !== workspaceId) throw new Error("Workspace changed");
      if (await this.closeCurrent()) await this.launch();
    }).finally(() => { this.scanning = undefined; });
    return this.scanning;
  }

  private async launch() {
    if (!this.binding) return;
    this.state = "starting";
    const { host, cookies, workspaceId } = this.binding;
    const profile = this.profile ??= await localProfile(this.base, this.installationId);
    const { name, env, dir, workspaces } = profile;
    if (await exists(join(dir, "daemon.pid"))) throw new Error("Existing local daemon requires inspection");
    const marker = join(dir, "daemon.shutdown.json");
    if (await exists(marker) && JSON.parse(await readFile(marker, "utf8")).cleanup_confirmed !== true)
      throw new Error("Previous cleanup not confirmed");
    const args = ["--profile", name, "--server-url", host.apiURL];
    await rm(join(dir, "config.json"), { force: true });
    // A previous shutdown may have lost the API after the child exited.
    // Scope the non-secret token ID to the original database instance.
    const instance = createHash("sha256").update(host.instance.id).digest("hex");
    const pending = join(dir, "revocation-" + instance + ".json");
    if (await exists(pending)) {
      const record = z.object({ id: z.string().uuid() }).parse(JSON.parse(await readFile(pending, "utf8")));
      await revokeSession(host, cookies, record.id);
      await rm(pending);
    }
    const probe = await promisify(execFile)(this.cli, ["daemon", "probe-runtimes", ...args],
      { env, cwd: dir, timeout: 15000, maxBuffer: 65536 });
    const data = z.object({ provider_summary: z.record(z.string(), z.number()) }).parse(JSON.parse(probe.stdout));
    this.tools = Object.keys(data.provider_summary).filter(k => ["claude", "codex"].includes(k));
    if (!this.tools.length) { this.state = "no-tools"; return; }
    this.session = await issueSession(host, cookies, workspaceId, localRequest,
      id => writePrivateJSON(pending, { id }));
    this.revocationFile = pending;
    const scope = createHash("sha256").update(JSON.stringify([this.installationId, host.instance.id, this.session.ownerId, workspaceId])).digest("hex");
    this.executions = join(dir,"executions",scope);
    this.grants = new DirectoryGrants(join(dir,"grants",scope),workspaceId,profile.daemonId);
    await writePrivateJSON(join(dir, "config.json"), { server_url: host.apiURL, token: this.session.token });
    await rm(marker, { force: true });
    const child = spawn(this.cli, ["daemon", "start", "--foreground", "--no-auto-update", "--no-auto-reload",
      "--workspaces-root", workspaces, ...args], { cwd: dir, stdio: ["ignore","ignore","ignore","pipe","pipe"],
      env: { ...env,
        ...(this.development && process.env.MULTICA_DEMAND_PREVIEW === "1" &&
          process.env.MULTICA_DEMAND_WORKSPACE_ID === workspaceId
          ? { MULTICA_DEMAND_PREVIEW: "1", MULTICA_DEMAND_WORKSPACE_ID: workspaceId }
          : {}),
        MULTICA_WORKBENCH_BOOT: await bootSession(), MULTICA_WORKBENCH_WORKSPACE: workspaceId, MULTICA_WORKBENCH_SCOPE: scope } });
    const done = new Promise<void>(resolve => {
      child.once("error", () => resolve());
      child.once("exit", () => resolve());
    });
    if (!child.pid || !child.stdio[3]) throw new Error("Could not start local daemon");
    this.process = { child, done, command: control(child) };
    const grantSocket = child.stdio[4] as Duplex;
    const lines = createInterface({input:grantSocket});
    grantSocket.on("error", () => lines.close());
    lines.on("line", line => {
      void this.authorize(line,child).catch(() => false).then(ok => {
        if (grantSocket.writable) grantSocket.write(JSON.stringify(ok)+"\n");
      });
    });
    this.enabled = true;
    const generation = ++this.generation;
    const observe = async () => {
      if (!this.enabled || !this.process || generation !== this.generation) return;
      if (child.exitCode !== null || child.signalCode !== null) { this.state = "disconnected"; return; }
      if (this.session && Date.now() >= this.session.expires - 300000) {
        if (await this.closeCurrent()) await this.launch();
        else this.timer = setTimeout(() => { void this.queue(observe).catch(() => undefined); }, 30000);
        return;
      }
      try {
        const port = z.object({ pid: z.literal(child.pid), port: z.number().int().positive().max(65535) })
          .parse(JSON.parse(await readFile(join(dir, "daemon.port"), "utf8")));
        const health = await localRequest("http://127.0.0.1:" + port.port + "/health", { timeout: 2000 });
        const status = z.object({ pid: z.literal(child.pid), profile: z.literal(name), daemon_id: z.literal(profile.daemonId),
          status: z.literal("running"), agents: z.array(z.string()) }).parse(await health.json());
        this.tools = status.agents.filter(name => name === "claude" || name === "codex").sort();
        const snapshot = await this.process.command("status");
        if (!snapshot.connected || !this.tools.length) throw new Error("Not registered");
        if (!this.session || host.state !== "ready") throw new Error("Service unavailable");
        await this.session.verify();
        if (snapshot.paused && (await this.process.command("resume", snapshot.generation)).paused) throw new Error("Not ready");
        this.state = "running";
      } catch {
        this.state = "disconnected";
        await this.process.command("freeze").catch(() => undefined);
      }
      this.timer = setTimeout(() => { void this.queue(observe).catch(() => undefined); }, 3000);
    };
    this.timer = setTimeout(() => { void this.queue(observe).catch(() => undefined); }, 1500);
  }

  private async closeCurrent(shutdown = false) {
    this.enabled = false;
    const proc = this.process;
    if (!proc && await exists(join(this.base,"daemon"))) {
      const profile = this.profile ??= await localProfile(this.base,this.installationId);
      await verifyPreviousShutdown(profile.dir);
    }
    if (proc && this.profile) {
      const { child, done, command } = proc;
      if (child.exitCode === null && child.signalCode === null) {
        let status = await command("freeze");
        const deadline = Date.now() + 60000;
        while (status.claims || status.active !== Object.keys(status.tasks).length) {
          if (Date.now() > deadline) throw new Error("Task handoff did not settle");
          await wait(100);
          status = await command("status");
        }
        if (status.active) {
          const choice = await this.decide(status.tasks);
          if (choice === "return") {
            if (!this.session || this.binding?.host.state !== "ready") throw new Error("Service unavailable");
            await this.session.verify();
            this.enabled = true;
            return false;
          }
          while (choice === "wait" && status.active) {
            await wait(500);
            status = await command("status");
          }
        }
        child.kill("SIGTERM");
      }
      await timed(done, 60000);
      const record = JSON.parse(await readFile(join(this.profile.dir, "daemon.shutdown.json"), "utf8"));
      if (record.pid !== child.pid || record.cleanup_confirmed !== true) throw new Error("Local task cleanup unconfirmed");
      this.process = undefined;
    }
    this.executions = undefined;
    this.grants = undefined;
    this.tools = [];
    clearTimeout(this.timer);
    this.generation++;
    if (this.session && this.profile) {
      await rm(join(this.profile.dir, "config.json"), { force: true });
      try {
        await this.session.revoke(this.binding?.cookies);
        if (this.revocationFile) await rm(this.revocationFile, { force: true });
      } catch (error) {
        if (!shutdown || !this.revocationFile || !await exists(this.revocationFile)) throw error;
        this.binding?.host.note("Local token revocation deferred until reconnection");
      }
      this.revocationFile = undefined;
      this.session = undefined;
    }
    this.state = "stopped";
    return true;
  }
  stop(shutdown = false) {
    return this.queue(async () => {
      const stopped = await this.closeCurrent(shutdown);
      if (stopped) this.binding = undefined;
      return stopped;
    });
  }
}
