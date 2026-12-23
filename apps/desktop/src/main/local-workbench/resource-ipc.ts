import { z } from "zod";
import { sessionHeaders } from "./daemon-session";
import { readGitHead, readGitPackage } from "./resource-git";
import { normalizeResourceSource, type ResourceSource } from "./resource-source";
import { ResourceScheduler } from "./resource-scheduler";
import { localRequest } from "./request";

const id = z.string().uuid();
const candidate = z.object({
  operation_id: id, candidate_id: z.string().min(1),
  git_commit: z.string().regex(/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/),
  manifest_sha256: z.string().regex(/^[a-f0-9]{64}$/),
});
const revision = z.number().int().positive();
const subscription = { workspace_id: id, subscription_id: id, revision };
const sourceFields = { repository: z.string(), branch: z.string(), directory: z.string() };
const card = z.object({
  ...sourceFields, id, revision, authorized: z.boolean(), auto_update: z.boolean().optional(),
  pending: candidate.extend({ branch: z.string().min(1).optional() }).nullish(),
});
const command = z.discriminatedUnion("action", [
  z.object({ action: z.literal("status"), workspace_id: id }).strict(),
  z.object({
    action: z.literal("install"), workspace_id: id, repository: z.string(), branch: z.string(),
    directory: z.string(), trust: z.literal(true), auto_update: z.boolean(),
  }).strict(),
  candidate.extend({ action: z.literal("resume"), workspace_id: id, runtime_id: id, subscription_id: id.optional() }).strict(),
  z.object({ action: z.literal("cancel"), workspace_id: id, operation_id: id, subscription_id: id.optional() }).strict(),
  z.object({ action: z.literal("check"), ...subscription, branch: z.string().min(1).optional() }).strict(),
  z.object({ action: z.literal("remove"), ...subscription }).strict(),
  z.object({ action: z.literal("toggle"), ...subscription, auto_update: z.boolean() }).strict(),
  candidate.extend({ action: z.literal("decision"), ...subscription, decision: z.enum(["apply", "keep"]) }).strict(),
]);
const result = z.object({
  repository: z.string().optional(), branch: z.string().optional(), directory: z.string().optional(),
  state: z.string().optional(), code: z.string().optional(), reason: z.string().optional(),
  error: z.string().optional(), recovery: z.string().optional(), path: z.string().optional(),
  operation_id: id.optional(), subscription_id: id.optional(), candidate_id: z.string().optional(),
  git_commit: z.string().optional(), manifest_sha256: z.string().optional(),
  runtimes: z.array(z.object({ id, name: z.string() })).optional(),
  revision: z.number().optional(), changes: z.array(z.string()).optional(),
});
type Pending = { restoreId?: string; workspace: string; source: ResourceSource; candidate: z.infer<typeof candidate> };
type Reply = z.infer<typeof result>;
type Command = z.infer<typeof command>;
type Host = { apiURL: string; url: string };
const failed = (code: string, reason: string, recovery = "Refresh and retry.") =>
  ({ state: "failed", code, reason, recovery });
const stale = () => failed("conflict", "Resource candidate changed", "Review the source and retry.");
const offline = () => failed("offline", "Resource downloads disabled", "Allow Optional Resource Downloads.");
const gitFailure = () => failed("git_failed", "Git read failed", "Check Git installation, branch and repository access.");
const endpoint = "/api/local/resource-subscriptions";

// One instance per authenticated workbench session. A renderer cannot provide
// the source for a resume, or provide package bytes instead of a Git fetch.
export class ResourceIPC {
  private pending = new Map<string, Pending>();
  private controller = new AbortController();
  private checks = new Map<string, { branch?: string; controller: AbortController; result: Promise<Reply> }>();
  private scheduler?: ResourceScheduler;

  constructor(
    private host: Host,
    private cookies: string[],
    private downloads: () => boolean,
    private current: () => Promise<boolean>,
  ) {}

  start(online: () => boolean, notify: () => void) {
    this.scheduler ??= new ResourceScheduler({
      enabled: () => this.downloads() && online(),
      workspaces: async () => {
        const data = await this.get("/api/workspaces");
        return z.array(z.object({ id })).parse(data).map(w => w.id);
      },
      subscriptions: async workspace => {
        const data = await this.get(endpoint, workspace);
        return z.array(card.extend({ auto_update: z.boolean() })).parse(data);
      },
      check: (workspace_id, subscription_id, revision) =>
        this.check({ action: "check", workspace_id, subscription_id, revision }, true),
      notify,
    });
    this.scheduler.start();
  }

  dispose() {
    this.scheduler?.stop();
    this.reset();
  }

  reset() {
    this.controller.abort();
    this.controller = new AbortController();
    this.checks.clear();
    this.pending.clear();
  }

  private headers(workspace?: string) {
    const headers: Record<string, string> = sessionHeaders(this.host, this.cookies);
    if (workspace) headers["X-Workspace-ID"] = workspace;
    return headers;
  }

  private async get(path: string, workspace?: string) {
    const signal = this.controller.signal;
    if (!await this.current() || signal.aborted) throw new Error("Session expired");
    const response = await localRequest(this.host.apiURL + path, { headers: this.headers(workspace) });
    if (!response.ok || !await this.current() || signal.aborted) throw new Error("Subscription unavailable");
    return response.json();
  }

  private async send(workspace: string, signal: AbortSignal, path: string, body: object,
    method = "POST", networkRequired = true): Promise<Reply> {
    if (!await this.current() || signal.aborted) return stale();
    if (networkRequired && !this.downloads()) return offline();
    const response = await localRequest(this.host.apiURL + endpoint + "/" + path, {
      method, headers: this.headers(workspace), body: JSON.stringify(body),
    });
    const data = result.parse(await response.json());
    if (!await this.current() || signal.aborted) return stale();
    if (!response.ok) return {
      ...failed(data.code ?? "internal", data.reason ?? data.error ?? "Resource request failed", data.recovery),
      path: data.path,
    };
    return data;
  }

  private async stop(workspace: string, signal: AbortSignal, operation_id: string, code: string) {
    this.pending.delete(operation_id);
    return this.send(workspace, signal, "result", { operation_id, code }, "POST", false);
  }

  private async evaluate(workspace: string, signal: AbortSignal, source: ResourceSource,
    operation_id: string, git_commit: string, body: object, restoreId?: string) {
    const reply = await this.send(workspace, signal, "evaluate", body);
    if (reply.state === "runtime" || (reply.state === "pending" && restoreId)) {
      const selected = candidate.parse(reply);
      if (selected.operation_id !== operation_id || selected.git_commit !== git_commit) return stale();
      this.pending.set(operation_id, { restoreId, workspace, source, candidate: selected });
    } else {
      this.pending.delete(operation_id);
    }
    return reply;
  }

  private async fetch(workspace: string, signal: AbortSignal, body: { branch?: string } & Record<string, unknown>, install?: ResourceSource) {
    const prepared = await this.send(workspace, signal, "prepare", body);
    if (prepared.state !== "prepared" || !prepared.operation_id) return prepared;
    const source = install ?? normalizeResourceSource(z.object(sourceFields).parse(prepared));
    const operation_id = prepared.operation_id;
    if (!this.downloads() || signal.aborted) return stale();
    if (body.branch && body.branch !== source.branch) {
      await this.stop(workspace, signal, operation_id, "source_changed");
      return stale();
    }
    let pack;
    try { pack = await readGitPackage(source, signal); }
    catch {
      await this.stop(workspace, signal, operation_id, "git_failed");
      return gitFailure();
    }
    return this.evaluate(workspace, signal, source, operation_id, pack.git_commit, { operation_id, ...pack },
      install ? prepared.subscription_id : undefined);
  }

  private check(input: Extract<Command, { action: "check" }>, automatic: boolean) {
    const { workspace_id, subscription_id, revision } = input;
    const key = workspace_id + "/" + subscription_id;
    const running = this.checks.get(key);
    if (running) return running.branch === input.branch ? running.result : Promise.resolve(stale());
    const controller = new AbortController();
    const signal = AbortSignal.any([controller.signal, this.controller.signal]);
    const result = this.fetch(workspace_id, signal, { subscription_id, revision, automatic, branch: input.branch })
      .catch(() => failed("internal", "Resource operation unavailable"))
      .finally(() => {
        if (this.checks.get(key)?.controller === controller) this.checks.delete(key);
      });
    this.checks.set(key, { branch: input.branch, controller, result });
    return result;
  }

  private async continue(input: Extract<Command, { action: "resume" | "decision" }>, signal: AbortSignal) {
    const { workspace_id: ws, subscription_id: sub, operation_id, candidate_id, git_commit, manifest_sha256 } = input;
    const identity = { operation_id, candidate_id, git_commit, manifest_sha256 };
    let entry = this.pending.get(operation_id);
    if (sub && entry?.restoreId !== sub) {
      // A pending update can outlive a session. Re-read the authorized source
      // and the precise pending candidate before consulting the remote.
      const current = card.parse(await this.get(endpoint + "/" + sub, ws));
      if (current.id !== sub || !current.authorized || !current.pending ||
          (input.action === "decision" && input.revision !== current.revision)) return stale();
      entry = { workspace: ws, source: normalizeResourceSource({ ...current, branch: current.pending.branch ?? current.branch }), candidate: current.pending };
    }
    if (!entry || entry.workspace !== ws || operation_id !== entry.candidate.operation_id ||
        candidate_id !== entry.candidate.candidate_id || git_commit !== entry.candidate.git_commit ||
        manifest_sha256 !== entry.candidate.manifest_sha256 || signal.aborted) return stale();
    const keep = input.action === "decision" && input.decision === "keep";
    if (!keep) {
      if (!this.downloads()) return offline();
      let head: string;
      try { head = await readGitHead(entry.source, signal); }
      catch { return gitFailure(); }
      if (head !== git_commit) {
        await this.stop(ws, signal, operation_id, "source_changed");
        if (input.action === "decision" && !entry.restoreId && !signal.aborted) {
          return this.check({ action: "check", workspace_id: ws, subscription_id: input.subscription_id, revision: input.revision, branch: entry.source.branch }, false);
        }
        return stale();
      }
    }
    if (input.action === "decision") {
      const reply = await this.send(ws, signal, input.subscription_id + "/decision",
        { ...identity, decision: input.decision, revision: input.revision }, "POST", !keep);
      if (reply.state === "applied") this.pending.delete(operation_id);
      return reply;
    }
    return this.evaluate(ws, signal, entry.source, operation_id, git_commit, { ...identity, runtime_id: input.runtime_id }, entry.restoreId);
  }

  async invoke(value: unknown) {
    const parsed = command.safeParse(value);
    if (!parsed.success) return failed("invalid_source", "Invalid resource subscription request");
    const input = parsed.data;
    const signal = this.controller.signal;
    const workspace = input.workspace_id;
    try {
      if (!await this.current() || signal.aborted) return stale();
      if (input.action === "status") return { resource_downloads: this.downloads() };
      if (input.action === "cancel") {
        if (!input.subscription_id && this.pending.get(input.operation_id)?.workspace !== workspace) return stale();
        return await this.stop(workspace, signal, input.operation_id, "cancelled");
      }
      if (input.action === "toggle" || input.action === "remove") {
        const { subscription_id, revision } = input;
        const remove = input.action === "remove";
        if (remove || !input.auto_update) this.checks.get(workspace + "/" + subscription_id)?.controller.abort();
        return await this.send(workspace, signal, subscription_id,
          remove ? { revision } : { revision, auto_update: input.auto_update }, remove ? "DELETE" : "PATCH", false);
      }
      if (input.action === "resume" || input.action === "decision") return await this.continue(input, signal);
      if (!this.downloads()) return offline();
      if (input.action === "check") return await this.check(input, false);
      let source: ResourceSource;
      try { source = normalizeResourceSource(input); }
      catch { return failed("invalid_source", "Invalid Git source", "Check repository, branch and directory."); }
      return await this.fetch(workspace, signal, { ...source, trusted: true, auto_update: input.auto_update }, source);
    } catch {
      return failed("internal", "Resource operation unavailable");
    }
  }
}
