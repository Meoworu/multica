import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { setTimeout as wait } from "node:timers/promises";
import { once } from "node:events";
import { createReadStream } from "node:fs";
import { createGunzip } from "node:zlib";
import { pipeline } from "node:stream/promises";
import { LocalDocker } from "./docker";
import { readActivation, resolveActivation, type LocalInstance, type LocalRelease } from "./config";
import { createLoopbackRelay, type LoopbackRelay } from "./relay";
import { localRequest } from "./request";

export class ChallengeUnavailable extends Error {}

export class LocalManager {
  readonly capability: import("../../shared/local-workbench").LocalCapability = { state: "unavailable", canClaim: false };

  async runCurrent(operation: () => Promise<void>, current: () => boolean, wait = false) {
    await this.exclusive(async () => {
      if (current()) await operation();
    }, { wait });
  }

  readonly diagnostics: string[] = [];
  state: "stopped" | "starting" | "ready" | "maintenance" | "error" = "stopped";
  private relays: LoopbackRelay[] = [];
  private busy = false;
  private running: Promise<unknown> | undefined;
  private pendingRecovery: LocalInstance | undefined;

  constructor(readonly docker: LocalDocker, readonly root: string, readonly resources: string, public instance: LocalInstance) {}

  get directory(): string { return join(this.root, "instances", this.instance.id); }
  get project(): string { return `multica-local-${this.instance.id}`; }
  get url(): string { return `http://127.0.0.1:${this.instance.webPort}`; }
  get apiURL(): string { return `http://127.0.0.1:${this.instance.apiPort}`; }
  get needsRecovery(): boolean { return this.pendingRecovery !== undefined; }

  async recoverSelection(previous: LocalInstance): Promise<LocalInstance> {
    this.pendingRecovery = previous;
    this.instance = previous;
    this.state = "error";
    try {
      const selected = await resolveActivation(this.root, previous, async (_selected, unselected) => {
        if (unselected) await this.stopInstance(unselected);
      });
      if (!selected) throw new Error("Missing recovery selection");
      this.instance = selected;
      this.pendingRecovery = undefined;
      this.state = "stopped";
      this.note("Instance selection durably recovered");
      return selected;
    } catch {
      this.note("Instance recovery is incomplete; services remain stopped");
      throw new Error("Could not confirm the active instance on disk. Services remain stopped; check disk capacity and retry Start.");
    }
  }

  note(message: string): void {
    this.diagnostics.push(`${new Date().toISOString()} ${message}`);
    if (this.diagnostics.length > 150) this.diagnostics.shift();
  }

  async exclusive<T>(operation: () => Promise<T>, options: { wait?: boolean } = {}): Promise<T> {
    while (this.busy && options.wait) await this.idle();
    if (this.busy) throw new Error("Another local maintenance operation is running. Please wait.");
    this.busy = true;
    const result = Promise.resolve().then(operation);
    this.running = result;
    try { return await result; } finally { this.busy = false; this.running = undefined; }
  }

  async idle(): Promise<void> { try { await this.running; } catch { /* The owning action reports its error. */ } }

  async compose(args: string[], timeout?: number, config = this.instance, signal?: AbortSignal): Promise<string> {
    const directory = join(this.root, "instances", config.id);
    await mkdir(directory, { recursive: true, mode: 0o700 });
    const variables: Record<string, string> = {
      LOCAL_POSTGRES_IMAGE: config.release.images.postgres,
      LOCAL_BACKEND_IMAGE: config.release.images.backend,
      LOCAL_WEB_IMAGE: config.release.images.frontend,
      LOCAL_INSTANCE_DIRECTORY: directory,
      LOCAL_DB_PASSWORD: config.dbPassword,
      LOCAL_JWT_SECRET: config.jwtSecret,
      LOCAL_VERIFICATION_SECRET: config.verificationSecret,
      LOCAL_WEB_PORT: String(config.webPort),
    };
    const env = Object.entries(variables).map(([key, value]) => `${key}=${JSON.stringify(value)}`).join("\n");
    const envPath = join(directory, "compose.env");
    await writeFile(envPath, env, { mode: 0o600 });
    return this.docker.run(["compose", "--project-name", `multica-local-${config.id}`, "--env-file", envPath,
      "--file", join(this.resources, "compose.yml"), ...args], timeout, signal);
  }

  async container(service: "backend" | "postgres" | "frontend", timeout?: number): Promise<string> {
    const id = await this.compose(["ps", "--all", "--quiet", service], timeout);
    if (!/^[a-f0-9]{12,64}$/.test(id)) throw new Error(`Local ${service} is unavailable. Start the workbench first.`);
    return id;
  }

  async prepare(release: LocalRelease, signal?: AbortSignal): Promise<void> {
    let cached = true;
    for (const image of Object.values(release.images)) {
      try { await this.docker.run(["image", "inspect", image], 120_000, signal); } catch { cached = false; break; }
    }
    signal?.throwIfAborted();
    if (cached) return;
    this.note("Loading bundled local images");
    const child = this.docker.stream(["image", "load"]);
    child.stdout.resume(); child.stderr.resume();
    const closed = new Promise<void>(resolve => child.once("close", () => resolve()));
    const completed = once(child, "close");
    const loading = AbortSignal.any([AbortSignal.timeout(600_000), ...(signal ? [signal] : [])]);
    try {
      const [[exit]] = await Promise.all([
        completed,
        pipeline(createReadStream(join(this.resources, "images.tar.gz")), createGunzip(), child.stdin, { signal: loading }),
        // Cancellation must still interrupt the wait after stdin has finished.
        new Promise<void>((resolve, reject) => {
          const abort = () => reject(loading.reason);
          if (loading.aborted) abort();
          else loading.addEventListener("abort", abort, { once: true });
          void closed.then(() => { loading.removeEventListener("abort", abort); resolve(); });
        }),
      ]);
      if (exit !== 0) throw new Error("Could not load bundled images. Check Docker storage and reinstall the local package.");
    } finally {
      if (child.exitCode === null && child.signalCode === null && child.pid) {
        child.kill("SIGTERM");
        const force = setTimeout(() => child.kill("SIGKILL"), 2_000);
        try { await closed; } finally { clearTimeout(force); }
      }
    }
    for (const image of Object.values(release.images)) await this.docker.run(["image", "inspect", image], 120_000, signal);
  }

  async servicesReady(): Promise<boolean> {
    const [api, web] = await Promise.all([
      localRequest(`${this.apiURL}/health`, { timeout: 3_000 }),
      localRequest(`${this.url}/login`, { timeout: 3_000 }),
    ]);
    return api.ok && web.ok;
  }

  async waitForServices(active = () => true, deadline = Date.now() + 180_000): Promise<void> {
    while (active()) {
      if (Date.now() >= deadline) throw new Error("Local services timed out. Retry Start.");
      try {
        if (await this.servicesReady()) return;
      } catch { /* The containers may still be starting. */ }
      if (Date.now() >= deadline) throw new Error("Local services did not become ready. Check the local machine and disk capacity, then retry Start.");
      if (active()) await wait(1_000);
    }
  }

  async start(options: { staging?: boolean; signal?: AbortSignal } = {}): Promise<void> {
    if (this.pendingRecovery) await this.recoverSelection(this.pendingRecovery);
    if (!options.staging) {
      try {
        const selected = await resolveActivation(this.root, undefined, async (selected, unselected) => {
          if (unselected) await this.stopInstance(unselected);
          if (selected.id !== this.instance.id) await this.stop();
        });
        if (selected) this.instance = selected;
      } catch (error) {
        try { await this.stop(); } catch { this.note("Services retained during recovery failure"); }
        this.state = "error";
        throw error;
      }
    }
    if (this.state === "ready") {
      try {
        if (await this.servicesReady()) return;
      } catch { /* Retry recreates unhealthy services and their loopback relays. */ }
      this.note("Local service health changed; restarting services");
    }
    this.state = "starting";
    this.note("Starting isolated local services");
    try {
      for (const relay of this.relays.splice(0)) await relay.close();
      options.signal?.throwIfAborted();
      await this.prepare(this.instance.release, options.signal);
      options.signal?.throwIfAborted();
      // Reserve both host ports before starting containers so conflicts fail clearly.
      // Containers may not exist on first start; reserve sockets before resolving their ID.
      let container = "";
      const transport = { stream: (args: string[]) => this.docker.stream(args.map((arg) => arg === "__BACKEND__" ? container : arg)) };
      this.relays.push(await createLoopbackRelay({ port: this.instance.webPort, webPort: this.instance.webPort, target: "web", container: "__BACKEND__", docker: transport }));
      this.relays.push(await createLoopbackRelay({ port: this.instance.apiPort, webPort: this.instance.webPort, target: "api", container: "__BACKEND__", docker: transport }));
      const deadline = Date.now() + 180_000;
      const up = ["up", "--detach", "--pull", "never", "--no-build"];
      await this.compose(up, 180_000, this.instance, options.signal);
      container = await this.container("backend", Math.max(1, deadline - Date.now()));
      await this.waitForServices(() => !options.signal?.aborted, deadline);
      options.signal?.throwIfAborted();
      this.state = "ready";
      this.note("Local API, frontend and database are ready");
    } catch (error) {
      for (const relay of this.relays.splice(0)) await relay.close();
      this.state = "error";
      this.note("Local startup failed");
      if (error && typeof error === "object" && "code" in error && error.code === "EADDRINUSE") {
        throw new Error(`Local ports ${this.instance.webPort} or ${this.instance.apiPort} are occupied. Stop the conflicting application and retry.`);
      }
      throw error;
    }
  }

  async stopInstance(instance: LocalInstance): Promise<void> {
    await this.compose(["stop"], 120_000, instance);
    const running = await this.compose(["ps", "--status", "running", "--quiet"], 30_000, instance);
    if (running.trim()) throw new Error("Local services are still running. Check the local machine and retry Start / Stop.");
  }

  async stop(): Promise<void> {
    this.state = "maintenance";
    try {
      for (const relay of this.relays.splice(0)) await relay.close();
      const activation = await readActivation(this.root);
      const instances = new Map([this.instance, ...(activation ? [activation.previous, activation.candidate] : [])].map((instance) => [instance.id, instance]));
      const results = await Promise.allSettled([...instances.values()].map((instance) => this.stopInstance(instance)));
      const failed = results.find((result) => result.status === "rejected");
      if (failed?.status === "rejected") throw failed.reason;
      this.state = "stopped";
      this.note("Local services stopped; data retained");
    } catch (error) {
      this.state = "error";
      this.note("Stopping services failed; check the local machine and retry");
      throw error;
    }
  }

  private challenge?: { instanceId: string; code: string; expires: number };

  async signIn(timeout?: number): Promise<string[]> {
    if (this.state !== "ready") throw new Error("Start the local workbench before signing in.");
    if (!this.challenge || this.challenge.instanceId !== this.instance.id || Date.now() >= this.challenge.expires) {
      const backend = await this.container("backend", timeout);
      const expires = Date.now() + 60_000;
      let raw: string;
      try {
        raw = await this.docker.run(["exec", backend, "/app/local_workbench", "auth"], timeout);
      } catch (error) {
        // A previous process may have issued a one-minute challenge before exiting.
        throw new ChallengeUnavailable("Could not obtain a local session. Check the local machine and retry Start.", { cause: error });
      }
      const response: unknown = JSON.parse(raw);
      if (!response || typeof response !== "object" || !("code" in response) || typeof response.code !== "string" || !/^\d{6}$/.test(response.code)) {
        throw new Error("Invalid private sign-in response");
      }
      this.challenge = { instanceId: this.instance.id, code: response.code, expires };
    }
    const result = await localRequest(`${this.apiURL}/auth/verify-code`, {
      method: "POST", headers: { "Content-Type": "application/json", Origin: this.url },
      body: JSON.stringify({ email: "owner@local.invalid", code: this.challenge.code }), timeout: timeout ?? 15_000,
    });
    if (result.ok || result.status === 400) this.challenge = undefined;
    if (!result.ok) throw new Error("Local session could not be established. Retry Start.");
    return result.headers.getSetCookie();
  }
}
