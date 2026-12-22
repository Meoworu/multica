import { createHmac } from "node:crypto";
import { readFile, stat } from "node:fs/promises";
import { join } from "node:path";
import { app, powerMonitor, safeStorage } from "electron";
import { z } from "zod";
import { writePrivateJSON } from "./config";
import { sessionHeaders } from "./daemon-session";
import { localRequest } from "./request";
import {
  destination,
  gateway,
  presetSchema,
  type Preset,
} from "./task-metrics-gateway";
import { drain, type LocalAPI } from "./task-metrics-sender";
import {
  candidates,
  manualBatch,
  readQueue,
  type Progress,
} from "./task-metrics-queue";
import { settingsWindow } from "./task-metrics-settings";

const stored = z.object({
  enabled: z.boolean(),
  history: z.boolean(),
  since: z.number().int().nonnegative().default(0),
  override: presetSchema.optional(),
});
type Settings = z.infer<typeof stored>;
const empty = { url: "", key: "", link: "" };
const decode = (key: string) =>
  key ? safeStorage.decryptString(Buffer.from(key, "base64")) : "";
const encode = (key: string) =>
  key ? safeStorage.encryptString(key).toString("base64") : "";
export class MetricsScheduler {
  private selection = new AbortController();
  workspaceChanged() {
    this.selection.abort();
    this.selection = new AbortController();
    this.close?.();
    this.close = undefined;
  }
  private progress = new Map<string, Progress>();
  private jobs = new Map<string, Promise<void>>();
  private enqueue(id: string, run: () => Promise<void>) {
    const previous = this.jobs.get(id) ?? Promise.resolve();
    const job = previous
      .catch(() => undefined)
      .then(run)
      .finally(() => {
        if (this.jobs.get(id) === job) this.jobs.delete(id);
      });
    this.jobs.set(id, job);
    return job;
  }
  private timer?: ReturnType<typeof setTimeout>;
  private scheduleSlot = () => {
    if (this.stopped) return;
    clearTimeout(this.timer);
    const now = new Date(Date.now());
    const next = new Date(now);
    next.setMinutes(Math.floor(now.getMinutes() / 10) * 10 + 10, 0, 0);
    this.timer = setTimeout(
      this.scheduleSlot,
      Math.max(1000, next.getTime() - now.getTime()),
    );
    this.scan();
  };
  private controller = new AbortController();
  private running = false;
  private again = false;
  private stopped = false;
  private preset: Preset = empty;
  private activation = 0;
  private close?: () => void;
  constructor(
    private root: string,
    private resources: string,
    private host: { apiURL: string; url: string },
    private cookies: string[],
    private secret: string,
    private active: () => Promise<boolean>,
  ) {}
  async start() {
    try {
      const p = presetSchema.parse(
        JSON.parse(
          await readFile(join(this.resources, "task-metrics.json"), "utf8"),
        ),
      );
      destination(p);
      // Establish the installation boundary before discovering workspaces.
      const marker = join(this.root, "task-metrics-activation.json");
      try {
        this.activation = z
          .number()
          .int()
          .positive()
          .parse(JSON.parse(await readFile(marker, "utf8")));
      } catch (e) {
        if (!(e instanceof Error && "code" in e && e.code === "ENOENT"))
          throw e;
        this.activation = Date.now();
        await writePrivateJSON(marker, this.activation);
      }
      this.preset = p;
    } catch {
      // Manual configuration remains available without a usable preset.
      this.activation = 0;
    }
    if (this.stopped) return;
    powerMonitor.on("resume", this.scheduleSlot);
    this.scheduleSlot();
  }
  stop() {
    this.stopped = true;
    this.controller.abort();
    clearTimeout(this.timer);
    if (this.timer) powerMonitor.off("resume", this.scheduleSlot);
    this.close?.();
  }
  private file(id: string) {
    return join(
      this.root,
      "task-metrics-" + z.string().uuid().parse(id) + ".json",
    );
  }
  private async read(id: string, createdAt = 0): Promise<Settings> {
    try {
      const settings = stored.parse(JSON.parse(await readFile(this.file(id), "utf8")));
      // A replacement marker cannot prove the scope of an older workspace,
      // even after the scheduler restarts.
      if (
        !settings.since &&
        !settings.history &&
        this.activation &&
        this.activation < Math.floor((await stat(this.file(id))).mtimeMs)
      ) {
        settings.since = Math.max(this.activation, createdAt);
        await writePrivateJSON(this.file(id), settings);
      }
      return settings;
    } catch (e) {
      if (!(e instanceof Error && "code" in e && e.code === "ENOENT")) throw e;
      const settings = {
        enabled: Boolean(this.preset.url),
        history: false,
        since: this.activation ? Math.max(this.activation, createdAt) : 0,
      };
      await writePrivateJSON(this.file(id), settings);
      return settings;
    }
  }
  private config(settings: Settings) {
    const o = settings.override;
    return o ? { ...o, key: decode(o.key) } : this.preset;
  }
  private async request(path: string, body?: Record<string, unknown>) {
    if (this.stopped || !(await this.active())) throw Error("inactive");
    const headers = {
      ...sessionHeaders(this.host, this.cookies),
      "X-Metrics-Local": createHmac("sha256", this.secret)
        .update("local-task-metrics-v1")
        .digest("hex"),
      "X-Workspace-ID": path.split("/")[1] ?? "",
    };
    const r = await localRequest(this.host.apiURL + "/api/" + path, {
      headers,
      method: body ? "POST" : "GET",
      body: body ? JSON.stringify(body) : undefined,
    });
    if (!r.ok) throw Error("local");
    return r.json();
  }
  private api(id: string, scope: Record<string, unknown> = {}): LocalAPI {
    return (op, body) =>
      this.request(
        "workspaces/" + id + "/task-metrics/" + op,
        body ? { ...scope, ...body } : undefined,
      );
  }
  private async authorized(
    id: string,
    scope: { since: number; target: string },
    mode = "auto",
  ) {
    const { version } = z
      .object({ version: z.string().uuid() })
      .parse(await this.api(id)("authorization", scope));
    return this.api(id, {
      ...scope,
      version,
      mode,
      pmoBase: this.preset.pmoBase,
    });
  }
  private scan = () => {
    if (this.running) {
      this.again = true;
      return;
    }
    this.running = true;
    void this.run(this.controller.signal)
      .catch(() => undefined)
      .finally(() => {
        this.running = false;
        if (this.again && !this.stopped) {
          this.again = false;
          this.scan();
        }
      });
  };
  private async run(signal: AbortSignal) {
    const list = z
      .array(
        z.object({ id: z.string().uuid(), created_at: z.string().optional() }),
      )
      .parse(await this.request("workspaces"));
    // Membership is not proof of deletion. Preserve explicit opt-outs through
    // account switches, loss of access and restores.
    for (const { id, created_at } of list) {
      if (signal.aborted) return;
      try {
        await this.api(id)("status");
        const settings = await this.read(id, Date.parse(created_at ?? "") || 0);
        if (!settings.enabled || (!settings.history && !settings.since)) continue;
        const config = this.config(settings);
        const remote = gateway(config, signal);
        const scope = {
          since: settings.history ? 0 : settings.since,
          target: remote.target,
        };

        const valid = async () =>
          !signal.aborted && (await this.active()) && !signal.aborted;
        if (!(await valid())) return;
        await this.enqueue(id, async () => {
          if (signal.aborted || this.progress.get(id)?.running) return;
          // A separate marker prevents concurrent preferences saves from resetting the slot. Old hourly markers are valid slot starts.
          const marker = this.file(id) + ".hour";
          const now = new Date(Date.now());
          const slot = now.setMinutes(Math.floor(now.getMinutes() / 10) * 10, 0, 0);
          try {
            if (JSON.parse(await readFile(marker, "utf8")) === slot) return;
          } catch (e) {
            if (!(e instanceof Error && "code" in e && e.code === "ENOENT"))
              throw e;
          }
          if (signal.aborted) return;
          const api = await this.authorized(id, scope);
          if (signal.aborted || this.progress.get(id)?.running) return;
          await writePrivateJSON(marker, slot);
          await drain(
            api,
            remote,
            async () => {
              if (!(await valid())) return false;
              await api("status");
              return valid();
            },
            () => !this.progress.get(id)?.running,
          );
        });
      } catch {
        // Isolate workspace configuration or access failures.
      }
    }
  }
  async open(id: string) {
    const selected = this.selection.signal;
    this.close?.();
    await this.api(id)("status");
    let settings = await this.read(id);
    const status = await this.api(id)(
      "status?since=" + (settings.history ? 0 : settings.since),
    );
    const zh = app.getLocale().startsWith("zh");
    let config = this.config(settings);
    if (this.stopped || selected.aborted) return;
    this.close = await settingsWindow(
      zh,
      settings,
      config,
      status,
      async (action, form) => {
        await this.api(id)("status");
        const restore = action === "restore";
        const candidate: Preset = restore
          ? this.preset
          : {
              url: form.url,
              link: form.link,
              key: form.clear
                ? ""
                : form.key ||
                  (config.url &&
                  form.url &&
                  new URL(form.url).origin === new URL(config.url).origin
                    ? config.key
                    : ""),
            };
        const valid =
          candidate.key && candidate.url && candidate.link
            ? destination(candidate)
            : undefined;
        if (action === "test") {
          await gateway(candidate, this.controller.signal).test();
          return;
        }
        if (restore && !this.preset.url) throw Error("configuration");
        if (form.enabled && !form.clear && !valid) throw Error("configuration");
        const enabled = restore || (form.enabled && !form.clear);
        const since = form.range === "now" ? Date.now() : settings.since || Date.now();
        const next = {
          enabled,
          history: form.range ? form.range === "history" : !restore && form.history,
          since,
          override: restore
            ? undefined
            : { ...candidate, key: encode(candidate.key) },
        };
        this.controller.abort();
        this.controller = new AbortController();
        await writePrivateJSON(this.file(id), next);
        settings = next;
        config = candidate;
        this.scan();
      },
      Boolean(this.preset.url),
      async (op, value) => {
        const local = this.api(id);
        const since = settings.history ? 0 : settings.since;
        let target = "";
        if (settings.history || settings.since) {
          try {
            target = destination(config).target;
          } catch {
            /* Local queue remains readable. */
          }
        }
        if (op !== "batch")
          return readQueue(
            local,
            op,
            value,
            since,
            target,
            this.progress.get(id),
            this.preset.pmoBase,
          );
        if (!target || this.progress.get(id)?.running)
          throw Error("configuration");
        const signal = AbortSignal.any([selected, this.controller.signal]);
        const remote = gateway(config, signal);
        const progress: Progress = {
          running: true,
          total: 0,
          sent: 0,
          skipped: 0,
          retry: 0,
        };
        this.progress.set(id, progress);
        const active = async () => {
          if (signal.aborted || !(await this.active())) return false;
          await local("status");
          return !signal.aborted;
        };
        try {
          const frozen = await candidates(local, { since, target });
          progress.total = frozen.length;
          await this.enqueue(id, async () => {
            if (!(await active())) return;
            const api = await this.authorized(id, { since, target }, "manual");
            await manualBatch(api, remote, active, progress, frozen);
          });
        } finally {
          progress.skipped = progress.total - progress.retry - progress.sent;
          progress.running = false;
        }
        return progress;
      },
    );
  }
}
