import { createHmac } from "node:crypto";
import { readFile } from "node:fs/promises";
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
import { settingsWindow } from "./task-metrics-settings";

const stored = z.object({
  enabled: z.boolean(),
  history: z.boolean(),
  since: z.number().int().nonnegative(),
  override: presetSchema.optional(),
});
type Settings = z.infer<typeof stored>;
const empty = { url: "", key: "", link: "" };
const decode = (key: string) =>
  key ? safeStorage.decryptString(Buffer.from(key, "base64")) : "";
const encode = (key: string) =>
  key ? safeStorage.encryptString(key).toString("base64") : "";
export class MetricsScheduler {
  private timer?: ReturnType<typeof setInterval>;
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
      destination(p, p.url);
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
      /* Non-team builds have no approved gateway. */
      return;
    }
    if (this.stopped) return;
    this.timer = setInterval(this.scan, 600000);
    powerMonitor.on("resume", this.scan);
    this.scan();
  }
  stop() {
    this.stopped = true;
    this.controller.abort();
    clearInterval(this.timer);
    if (this.timer) powerMonitor.off("resume", this.scan);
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
      return stored.parse(JSON.parse(await readFile(this.file(id), "utf8")));
    } catch (e) {
      if (!(e instanceof Error && "code" in e && e.code === "ENOENT")) throw e;
      const settings = {
        enabled: true,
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
  ) {
    const { version } = z
      .object({ version: z.string().uuid() })
      .parse(await this.api(id)("authorization", scope));
    return this.api(id, { ...scope, version, pmoBase: this.preset.pmoBase });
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
        if (!settings.enabled) continue;
        const config = this.config(settings);
        const remote = gateway(config, this.preset.url, signal);
        if (!settings.since) {
          settings.since = Date.now();
          await writePrivateJSON(this.file(id), settings);
        }
        const scope = {
          since: settings.history ? 0 : settings.since,
          target: remote.target,
        };

        const valid = async () =>
          !signal.aborted && (await this.active()) && !signal.aborted;
        if (!(await valid())) return;
        const api = await this.authorized(id, scope);
        await drain(api, remote, async () => {
          if (!(await valid())) return false;
          await api("status");
          return valid();
        });
      } catch {
        /* A missing preset or unavailable workspace cannot authorize a send. */
      }
    }
  }
  async open(id: string) {
    this.close?.();
    await this.api(id)("status");
    let settings = await this.read(id);
    const status = await this.api(id)(
      "status?since=" + (settings.history ? 0 : settings.since),
    );
    const zh = app.getLocale().startsWith("zh");
    const config = this.config(settings);
    if (this.stopped) return;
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
              key: form.clear ? "" : form.key || config.key,
            };
        const valid =
          candidate.key && candidate.url && candidate.link
            ? destination(candidate, this.preset.url)
            : undefined;
        if (action === "test") {
          await gateway(
            candidate,
            this.preset.url,
            this.controller.signal,
          ).find("00000000-0000-4000-8000-000000000000");
          return;
        }
        if (action === "recheck") {
          if (!valid) throw Error("configuration");
          const api = await this.authorized(id, {
            target: valid.target,
            since: settings.since,
          });
          await api("recheck", { issue: form.issue });
          this.scan();
          return;
        }
        const enabled = restore || form.enabled;
        const since =
          enabled && valid
            ? (settings.enabled && settings.since) || Date.now()
            : 0;
        const next = {
          enabled,
          history: !restore && form.history,
          since,
          override: restore
            ? undefined
            : { ...candidate, key: encode(candidate.key) },
        };
        this.controller.abort();
        this.controller = new AbortController();
        await writePrivateJSON(this.file(id), next);
        settings = next;
        this.scan();
      },
    );
  }
}
