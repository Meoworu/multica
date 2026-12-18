import { DaemonRecoveryPolicy, runDaemonRecoveryAttempt } from "../daemon-recovery";
import { execFile, spawn, type ChildProcess } from "node:child_process";
import { createHash } from "node:crypto";
import { readFile, readdir, rm } from "node:fs/promises";
import { Diagnostics } from "./diagnostics";
import { DirectoryGrants, resourceSchema, inspectFolders, type FolderIssue } from "./directory-grants";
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
  healthy: z.boolean().optional(), registration: z.string().optional(),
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
    if (!response.ok) throw new Error("Resource query failed");
    const resources = z.object({resources: z.array(z.unknown())}).parse(await response.json()).resources;
    const live = resources.find(r => resourceSchema.safeParse(r).data?.id === target.resource);
    return !!live && await grants.authorize(live,target) && this.grants === grants && this.process?.child === child;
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
    const result = await grants.confirm(path, matches[0]);
    if (result) void this.recheck();
    return result;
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
  private reason?: string;
  private intent = 0;
  private policy = new DaemonRecoveryPolicy();
  private registration?: string;
  diagnostics?: Diagnostics;
  private folders: FolderIssue[] = [];
  private inspection = 0;
  private enabled = false;
  private executions?: string;

  async recheck() {
    const {binding, profile, diagnostics} = this;
    if (!binding || !profile) return;
    const check = ++this.inspection;
    const {host,workspaceId,cookies} = binding;
    const get = async (path:string) => {
      if (check !== this.inspection) throw new Error("Workspace changed");
      const response = await localRequest(host.apiURL+"/api"+path,{headers:{
        Cookie:cookies.map(v => v.split(";")[0]).join("; "), "X-Workspace-ID":workspaceId,
      }});
      if (!response.ok || check !== this.inspection) throw new Error("Resource query failed");
      return response.json();
    };
    this.folders = [];
    try {
      const owner = z.object({id:z.string().uuid(),email:z.literal("owner@local.invalid")}).parse(await get("/me"));
      const scope = this.scope(binding,owner.id,"grants");
      const grants = new DirectoryGrants(join(profile.dir,"grants",scope),workspaceId,profile.daemonId);
      const issues = await inspectFolders(grants,profile.daemonId,workspaceId,get);
      if (check !== this.inspection || binding !== this.binding) return;
      this.folders = issues;
      for (const issue of issues) void diagnostics?.record({event:"directory",reason:issue.reason,id:issue.resource});
    } catch {
      if (check !== this.inspection) return;
      this.folders = [{project:"",reason:"query",checkedAt:Date.now()}];
      void diagnostics?.record({event:"directory",reason:"query"});
    }
  }

  private scope({host,workspaceId}:Binding,owner:string,kind: "instance" | "grants" = "instance") {
    const { id, grantInstanceId } = host.instance;
    const scopeId = kind === "grants" ? (grantInstanceId ?? id) : id;
    return createHash("sha256").update(JSON.stringify([this.installationId,scopeId,owner,workspaceId])).digest("hex");
  }

  private async recordIsolations(dir:string, log:Diagnostics) {
    for (const file of await readdir(dir)) {
      if (!/^[a-f0-9]{64}\.json$/.test(file)) continue;
      const record = JSON.parse(await readFile(join(dir,file),"utf8"));
      if (this.executions !== dir || this.diagnostics !== log) return;
      if (record.Phase === "quarantined") await log.record({event:"isolation",reason:"task_not_visible",id:record.ID});
    }
  }

  async reviewTasks(confirm: (id:string, phase:string, eligible:boolean) => Promise<boolean>) {
    const {binding,session,executions,intent} = this;
    if (!binding || !session || !executions || !await exists(executions)) return 0;
    let count = 0;
    for (const file of await readdir(executions)) {
      if (!/^[a-f0-9]{64}\.json$/.test(file)) continue;
      const record = z.object({ID:z.string().uuid(),Workspace:z.literal(binding.workspaceId),Phase:z.enum(["confirmed","interrupted","running","pending","quarantined"]),IsolatedAt:z.string().optional(),Reason:z.literal("task_not_visible").optional(),Runtime:z.string(),Dispatch:z.string(),Target:z.string()})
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
      if (!await confirm(record.ID,record.Phase==="quarantined" ? [record.Phase,record.IsolatedAt,record.Reason].join(" · ") : record.Phase,eligible) || !eligible) continue;
      await session.verify();
      if (!await check() || intent !== this.intent || session !== this.session || !this.enabled || this.state !== "running")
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

  constructor(private base: string, private installationId: string, private cli: string, private decide: Decision) {}
  get status() {
    return { state: this.state, folders: this.folders, logFailed: this.diagnostics?.failed, reason: this.reason, ...this.policy.progress, daemonId: this.profile?.daemonId, deviceName: this.profile?.deviceName,
      tools: this.tools, workspaceId: this.binding?.workspaceId };
  }
  private queue<T>(fn: () => Promise<T>) {
    const intent = this.intent;
    const result = this.serial.then(fn);
    this.serial = result.then(() => {}, () => { if (intent === this.intent && this.state !== "recovery_paused") this.state = "disconnected"; });
    return result;
  }

  connect(host: LocalManager, cookies: string[], workspaceId: string) {
    const intent = ++this.intent;
    return this.queue(async () => {
      if (intent !== this.intent) return;
      if (this.binding?.host === host && this.binding.cookies === cookies &&
          this.binding.workspaceId === workspaceId && this.state === "running") {
        this.schedule(intent);
        return;
      }
      if (this.binding && !await this.closeCurrent()) throw new Error("Workspace switch cancelled");
      if (intent !== this.intent) return;
      this.binding = { host, cookies, workspaceId };
      this.profile ??= await localProfile(this.base,this.installationId);
      const scope = this.scope(this.binding,"owner@local.invalid");
      this.diagnostics = new Diagnostics(join(this.profile.dir,"events-"+scope+".json"));
      void this.recheck();
      this.policy.reset();
      await this.start(intent);
    });
  }

  rescan(workspaceId: string) {
    if (this.binding?.workspaceId !== workspaceId) return Promise.reject(new Error("Workspace changed"));
    if (this.scanning) return this.scanning;
    const intent = ++this.intent;
    this.scanning = this.queue(async () => {
      if (intent !== this.intent || !await this.closeCurrent()) return;
      void this.recheck();
      this.policy.reset();
      await this.start(intent);
    }).finally(() => { this.scanning = undefined; });
    return this.scanning;
  }

  private async start(intent: number) {
    if (intent !== this.intent) return;
    this.enabled = true;
    try {
      await this.launch(intent);
    } catch (error) {
      if (!this.enabled) throw error;
      this.reason = "start_failed";
      void this.diagnostics?.record({event:"failure",reason:"start_failed"});
      throw error;
    } finally {
      this.schedule(intent, 1500);
    }
  }

  private schedule(intent: number, delay = 3000) {
    if (!this.enabled || intent !== this.intent || this.state === "no-tools" || this.policy.isPaused) return;
    clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      void this.queue(async () => {
        if (!this.enabled || this.intent !== intent) return;
        try { await this.observe(intent); }
        finally { this.schedule(intent); }
      }).catch(() => undefined);
    }, delay);
  }

  private async launch(intent: number) {
    if (!this.binding || intent !== this.intent) return;
    this.reason = undefined;
    this.registration = undefined;
    this.state = "starting";
    void this.diagnostics?.record({event:"start"});
    const { host, cookies, workspaceId } = this.binding;
    const profile = this.profile ??= await localProfile(this.base, this.installationId);
    const { name, env, dir, workspaces } = profile;
    try { await verifyPreviousShutdown(dir); }
    catch (error) {
      this.reason = "cleanup";
      this.enabled = false;
      this.state = "recovery_paused";
      void this.diagnostics?.record({event:"failure", reason:"cleanup"});
      throw error;
    }
    const marker = join(dir, "daemon.shutdown.json");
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
    const scope = this.scope(this.binding,this.session.ownerId);
    this.executions = join(dir,"executions",scope);
    this.grants = new DirectoryGrants(join(dir,"grants",this.scope(this.binding,this.session.ownerId,"grants")),workspaceId,profile.daemonId);
    await writePrivateJSON(join(dir, "config.json"), { server_url: host.apiURL, token: this.session.token });
    await rm(marker, { force: true });
    const boot = await bootSession();
    if (intent !== this.intent || !this.enabled) return;
    const child = spawn(this.cli, ["daemon", "start", "--foreground", "--no-auto-update", "--no-auto-reload",
      "--workspaces-root", workspaces, ...args], { cwd: dir, stdio: ["ignore","ignore","ignore","pipe","pipe"],
      env: { ...env,
        MULTICA_WORKBENCH_BOOT: boot, MULTICA_WORKBENCH_WORKSPACE: workspaceId, MULTICA_WORKBENCH_SCOPE: scope } });
    const log = this.diagnostics;
    child.once("exit",code => { void log?.record({event:"exit",code}); });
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
      void this.authorize(line,child).catch(error => {
        if (error?.code === "ENOENT") return false;
        if (this.process?.child === child) this.reason = "resource_unavailable";
        return null;
      }).then(ok => {
        if (grantSocket.writable) grantSocket.write(JSON.stringify(ok)+"\n");
      });
    });
  }

  private async observe(intent: number) {
    const proc = this.process;
    const alive = () => !!proc && proc.child.exitCode === null && proc.child.signalCode === null;
    const current = () => this.enabled && this.intent === intent && !!this.binding;
    const observe = (state: "running" | "stopped" | "starting") => this.policy.observe({
      state, desiredRunning: current(), externalDaemonObserved: false, lifecycleBusy: false, now: Date.now(),
    });
    if (!proc || !alive()) {
      this.state = "waiting";
      if (proc) this.reason = "exited";
      const decision = observe("stopped");
      if (decision === "pause") { this.state = "recovery_paused"; return; }
      if (decision !== "confirm") return;
      await runDaemonRecoveryAttempt({
        startAllowed: current, desiredRunning: current, confirmAlive: async () => alive(),
        pidConfirmedAbsent: async () => !this.profile || !await exists(join(this.profile.dir, "daemon.pid")),
        recordPidDeferral: () => this.policy.recordPidDeferral(Date.now()),
        recordPidAbsent: () => this.policy.recordPidAbsent(),
        onPidFallback: () => { this.reason = "cleanup"; },
        start: async () => {
          try {
            await this.closeCurrent(true, true);
          } catch {
            this.reason = "cleanup";
            void this.diagnostics?.record({event:"failure",reason:"cleanup"});
            this.state = "recovery_paused";
            this.enabled = false;
            return { success: false };
          }
          if (!current()) return { success: false };
          this.policy.recordRecoveryAttempt(Date.now());
          void this.diagnostics?.record({event:"retry",attempts:this.policy.progress.attempts});
          try {
            await this.launch(intent);
            return { success: true };
          } catch {
            if (!this.enabled) return { success: false };
            this.reason = "start_failed";
            void this.diagnostics?.record({event:"failure",reason:"start_failed"});
            this.state = "waiting";
            return { success: false };
          }
        },
        stop: async () => ({ success: await this.closeCurrent() }),
      });
      return;
    }
    if (!this.profile || !this.binding) return;
    const profile = this.profile;
    const {dir,name} = profile;
    const {child,command} = proc;
    const {host} = this.binding;
    if (this.session && Date.now() >= this.session.expires - 300000) {
      if (await this.closeCurrent()) await this.start(intent);
      return;
    }
    try {
      const port = z.object({ pid: z.literal(child.pid), port: z.number().int().positive().max(65535) })
        .parse(JSON.parse(await readFile(join(dir, "daemon.port"), "utf8")));
      const health = await localRequest("http://127.0.0.1:" + port.port + "/health", { timeout: 2000 });
      const status = z.object({ pid: z.literal(child.pid), profile: z.literal(name), daemon_id: z.literal(profile.daemonId),
        status: z.literal("running"), agents: z.array(z.string()) }).parse(await health.json());
      this.tools = status.agents.filter(name => name === "claude" || name === "codex").sort();
      const snapshot = await command("status");
      if (!current()) return;
      if (!snapshot.connected || !snapshot.healthy || !this.tools.length) throw new Error("Not registered");
      if (!this.session || host.state !== "ready") throw new Error("Service unavailable");
      if (this.registration !== snapshot.registration) observe("starting");
      this.registration = snapshot.registration;
      if (snapshot.paused || this.state !== "running") {
        try { await this.session.verify(); }
        catch (error) {
          this.reason = error instanceof Error && ["Local session rejected","Invalid daemon access"].includes(error.message) ? "auth" : "offline";
          throw error;
        }
      }
      if (!current()) return;
      if (snapshot.paused && (await command("resume", snapshot.generation)).paused) throw new Error("Not ready");
      if (!current()) return;
      if (this.state !== "running" && this.executions && this.diagnostics)
        void this.recordIsolations(this.executions,this.diagnostics).catch(() => undefined);
      observe("running");
      this.state = "running";
      this.reason = undefined;
    } catch {
      if (!current()) return;
      observe("starting");
      const auth = this.reason === "auth";
      if (this.state === "running") void this.diagnostics?.record({event:"failure",reason:auth?"auth":"offline"});
      this.state = auth ? "auth_expired" : "disconnected";
      this.reason = auth ? "auth" : "offline";
      await command("freeze").catch(() => undefined);
    }
  }

  private async closeCurrent(shutdown = false, recovering = false) {
    if (!recovering) this.enabled = false;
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
            this.schedule(this.intent);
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
      await verifyPreviousShutdown(this.profile.dir);
      this.process = undefined;
    }
    this.executions = undefined;
    this.grants = undefined;
    this.tools = [];
    clearTimeout(this.timer);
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
    if (!recovering) this.inspection++;
    await this.diagnostics?.flush();
    this.state = "stopped";
    return true;
  }
  stop(shutdown = false) {
    ++this.intent;
    clearTimeout(this.timer);
    return this.queue(async () => {
      const stopped = await this.closeCurrent(shutdown);
      if (stopped) { this.binding = undefined; this.folders = []; }
      return stopped;
    });
  }
}
