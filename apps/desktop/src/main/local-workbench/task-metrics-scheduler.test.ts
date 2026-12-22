// @vitest-environment node
import { EventEmitter } from "node:events";
import { readFile, readdir, mkdtemp, writeFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, vi, it } from "vitest";
import { MetricsScheduler } from "./task-metrics-scheduler";
import { localRequest } from "./request";
import { powerMonitor } from "electron";
import { settingsWindow } from "./task-metrics-settings";

vi.mock("electron", async () => ({
  app: { getLocale: () => "en" },
  powerMonitor: new (await import("node:events")).EventEmitter(),
  safeStorage: {
    encryptString: (s: string) => Buffer.from(s),
    decryptString: (b: Buffer) => b.toString(),
  },
}));
vi.mock("./request", () => ({ localRequest: vi.fn() }));
vi.mock("./task-metrics-settings", () => ({
  settingsWindow: vi.fn(async () => () => {}),
}));
vi.mock("./task-metrics-sender", () => ({
  developer: async () => "test",
  deliver: async () => "sent",
  drain: async (api: (op: string, body: object) => Promise<unknown>) =>
    api("claim", {}),
}));

it("keeps activation boundary across restarts, respects opt-out and explicit history", async () => {
  const root = await mkdtemp(join(tmpdir(), "local-report-"));
  const id = "12345678-4321-4321-8234-123456789abc";
  const preset = {
    url: "https://example.invalid/v1/workflows/run",
    link: "https://example.feishu.cn/base/sample?table=tblTest",
    key: "test",
  };
  const claims: number[] = [];
  let status = 0;
  let allowed = true,
    visible = true;
  vi.mocked(localRequest).mockImplementation(async (path, options) => {
    if (path.endsWith("workspaces"))
      return Response.json(visible ? [{ id }] : []);
    expect(options?.headers?.["X-Metrics-Local"]).toHaveLength(64);
    if (path.endsWith("/status")) status++;
    if (!allowed) return new Response(null, { status: 403 });
    if (path.endsWith("/claim"))
      claims.push(JSON.parse(options?.body ?? "{}").since);
    return Response.json({ version: id });
  });
  const make = () =>
    new MetricsScheduler(
      root,
      root,
      { url: "http://127.0.0.1", apiURL: "http://127.0.0.1" },
      ["multica_csrf=x"],
      "test",
      async () => true,
    );
  let job = make();
  const clock = vi
    .spyOn(Date, "now")
    .mockReturnValue(new Date(2026, 11, 18, 13, 59).getTime());
  try {
    await writeFile(join(root, "task-metrics.json"), JSON.stringify(preset));
    await job.start();
    await vi.waitFor(() => expect(claims).toHaveLength(1));
    expect(claims[0]).toBeGreaterThan(0);
    (powerMonitor as EventEmitter).emit("resume");
    await vi.waitFor(() => expect(status).toBeGreaterThan(1));
    job.stop();
    job = make();
    await job.start();
    await vi.waitFor(() => expect(status).toBeGreaterThan(2));
    await vi.waitFor(() => expect(job["running"]).toBe(false));
    expect(claims).toHaveLength(1);
    clock.mockReturnValue(new Date(2026, 11, 18, 14, 1).getTime());
    (powerMonitor as EventEmitter).emit("resume");
    await vi.waitFor(() => expect(claims).toHaveLength(2));
    expect(new Set(claims).size).toBe(1);
    async function save(enabled: boolean, history: boolean) {
      await job.open(id);
      const fn = vi.mocked(settingsWindow).mock.calls.at(-1)![4];
      await fn("save", {
        ...preset,
        key: "",
        issue: "",
        clear: false,
        enabled,
        history,
      });
    }
    const file = join(root, "task-metrics-" + id + ".json");
    await writeFile(file+".hour",String(new Date(2026,11,18,14).getTime()));
    for(let minute=10; minute<60;minute+=10){
      clock.mockReturnValue(new Date(2026,11,18,14,minute).getTime());
      (powerMonitor as EventEmitter).emit("resume");
      (powerMonitor as EventEmitter).emit("resume");
      await vi.waitFor(()=>expect(claims.length).toBe(2+minute/10));
    }
    claims.splice(2);
    await save(false,false);
    expect(JSON.parse(await readFile(file,"utf8")).since).toBe(claims[0]);
    await job.open(id);
    const queue=vi.mocked(settingsWindow).mock.calls.at(-1)![6]!;
    vi.mocked(localRequest).mockResolvedValueOnce(Response.json({total:1,rows:[{issue:id,identifier:"WORK-3",revision:1,title:"task",result:"done",status:"pending"}],pending:1,failed:0,sending:0,sendable:1,historyCount:0}));
    expect(await queue("list","1")).toMatchObject({sendable:1});
    vi.mocked(localRequest)
      .mockResolvedValueOnce(Response.json([{issue:id,revision:1}]))
      .mockResolvedValueOnce(Response.json({}))
      .mockResolvedValueOnce(Response.json({version:id}))
      .mockResolvedValueOnce(Response.json({}))
      .mockResolvedValueOnce(Response.json([{
        issue:id,lease:id,revision:1,verify:false,digest:"a".repeat(64),snapshot:{traceId:id}
      }]));
    const markerBefore=await readFile(file+".hour","utf8");
    expect(await queue("batch","")).toMatchObject({sent:1,skipped:0,total:1});
    expect(JSON.parse(await readFile(file,"utf8")).enabled).toBe(false);
    expect(await readFile(file+".hour","utf8")).toBe(markerBefore);
    const last = status;
    (powerMonitor as EventEmitter).emit("resume");
    await vi.waitFor(() => expect(status).toBeGreaterThan(last));
    job.stop();
    job = make();
    await job.start();
    await vi.waitFor(() => expect(status).toBeGreaterThan(last + 1));
    expect(claims).toHaveLength(2);
    job.stop();
    job = make();
    await job.start();
    await vi.waitFor(() => expect(status).toBeGreaterThan(last + 2));
    expect(claims).toHaveLength(2);
    clock.mockReturnValue(new Date(2026, 11, 20).getTime());
    await save(true, true);
    await vi.waitFor(() => expect(claims.at(-1)).toBe(0));
    job.stop();
    job = make();
    await job.start();
    await vi.waitFor(() => expect(claims).toHaveLength(3));
    await save(false, false);
    allowed = false;
    job.stop();
    const before = status;
    job = make();
    await job.start();
    await vi.waitFor(() => expect(status).toBeGreaterThan(before));
    await expect(job.open(id)).rejects.toThrow("local");
    expect(claims).toHaveLength(3);
    visible = false;
    (powerMonitor as EventEmitter).emit("resume");
    await vi.waitFor(async () =>
      expect(await readdir(root)).toContain("task-metrics-" + id + ".json"),
    );
    job.stop();
    visible = true;
    allowed = true;
    job = make();
    await job.start();
    await job.open(id);
    expect(vi.mocked(settingsWindow).mock.calls.at(-1)![1].enabled).toBe(false);
    expect(claims).toHaveLength(3);
  } finally {
    job.stop();
    clock.mockRestore();
    await rm(root, { recursive: true, force: true });
  }
});

it("includes first tasks in a workspace created between scans without including pre-install history", async () => {
  const root = await mkdtemp(join(tmpdir(), "local-report-"));
  const id = "12345678-4321-4321-8234-123456789abc";
  const make = () =>
    new MetricsScheduler(
      root,
      root,
      { url: "http://127.0.0.1", apiURL: "http://127.0.0.1" },
      ["multica_csrf=x"],
      "test",
      async () => true,
    );
  let job = make();
  let workspaces: { id: string; created_at: string }[] = [];
  const claims: number[] = [];
  const first = Date.now() - 600000;
  vi.mocked(localRequest).mockImplementation(async (path, options) => {
    if (path.endsWith("workspaces")) return Response.json(workspaces);
    if (path.endsWith("claim"))
      claims.push(JSON.parse(options?.body ?? "{}").since);
    return Response.json({ version: id });
  });
  try {
    await writeFile(
      join(root, "task-metrics.json"),
      JSON.stringify({
        url: "https://example.invalid/v1/workflows/run",
        link: "https://example.feishu.cn/base/sample?table=tblTest",
        key: "test",
      }),
    );
    const clock = vi.spyOn(Date, "now").mockReturnValue(first);
    await job.start();
    job.stop();
    clock.mockRestore();
    expect(
      JSON.parse(
        await readFile(join(root, "task-metrics-activation.json"), "utf8"),
      ),
    ).toBe(first);
    workspaces = [
      { id, created_at: new Date(first + 1000).toISOString() },
      {
        id: "12345678-4321-4321-8234-123456789abd",
        created_at: new Date(first - 1000).toISOString(),
      },
    ];
    job = make();
    await job.start();
    await vi.waitFor(() => expect(claims).toEqual([first + 1000, first]));
  } finally {
    vi.restoreAllMocks();
    job.stop();
    await rm(root, { recursive: true, force: true });
  }
});

it("starts without a preset and never forwards saved credentials to a changed origin", async () => {
  const root = await mkdtemp(join(tmpdir(), "manual-report-"));
  const id = "12345678-4321-4321-8234-123456789ab1";
  const form = {
    url: "https://first.invalid/v1",
    link: "https://example.feishu.cn/base/sample?table=tblTest",
    key: "test",
    enabled: true,
    history: false,
    clear: false,
    issue: "",
  };
  const claims: number[] = [];
  vi.mocked(localRequest).mockImplementation(async (path, options) => {
    if (path.endsWith("workspaces")) return Response.json([{ id }]);
    if (path.endsWith("/claim"))
      claims.push(JSON.parse(options?.body ?? "{}").since);
    return Response.json({ version: id });
  });
  const make = () =>
    new MetricsScheduler(
      root,
      root,
      { url: "http://127.0.0.1", apiURL: "http://127.0.0.1" },
      ["multica_csrf=x"],
      "test",
      async () => true,
    );
  let job = make();
  try {
    await job.start();
    await job.open(id);
    const save = vi.mocked(settingsWindow).mock.calls.at(-1)![4];
    await save("save", form);
    await vi.waitFor(() => expect(claims.length).toBeGreaterThan(0));
    await expect(
      save("test", { ...form, key: "", url: "https://other.invalid/v1" }),
    ).rejects.toThrow();
    await expect(
      save("save", { ...form, key: "", url: "https://first.invalid:8080/v1" }),
    ).rejects.toThrow();
    await save("save", { ...form, key: "" });
    job.stop();
    const count = claims.length;
    job = make();
    await job.start();
    await vi.waitFor(() => expect(job["running"]).toBe(false));
    expect(claims).toHaveLength(count);
    expect(new Set(claims).size).toBe(1);
  } finally {
    job.stop();
    await rm(root, { recursive: true, force: true });
  }
});


it.each(["now", "history"] as const)("restores missing scope with %s and preserves opt-out", async range => {
  const root = await mkdtemp(join(tmpdir(), "metrics-recovery-"));
  const id = "12345678-4321-4321-8234-123456789abc";
  const path = join(root, "task-metrics-" + id + ".json");
  const form = {
    url: "https://example.invalid/v1", link: "https://example.feishu.cn/base/sample?table=tblTest",
    key: "test", enabled: false, clear: false, history: false, issue: "", range,
  };
  const job = new MetricsScheduler(root, root, {url:"http://127.0.0.1",apiURL:"http://127.0.0.1"}, ["multica_csrf=x"], "test", async () => true);
  vi.mocked(localRequest).mockImplementation(async path =>
    Response.json(path.endsWith("workspaces") ? [{id}] : {version:id}));
  try {
    await writeFile(path, JSON.stringify({
      enabled:false, history:false,
      override:{url:form.url,link:form.link,key:Buffer.from(form.key).toString("base64")},
    }));
    await job.start();
    await vi.waitFor(()=>expect(job["running"]).toBe(false));
    await job.open(id);
    const call = vi.mocked(settingsWindow).mock.calls.at(-1)!;
    await expect(call[6]("batch","")).rejects.toThrow("configuration");
    await call[4]("save",form);
    await vi.waitFor(()=>expect(job["running"]).toBe(false));
    const saved = JSON.parse(await readFile(path, "utf8"));
    expect(saved.enabled).toBe(false);
    expect(saved.history).toBe(range==="history");
    expect(saved.since).toBeGreaterThan(0);
    expect(await readdir(root)).not.toContain("task-metrics-"+id+".json.hour");
  } finally {
    job.stop();
    await rm(root,{recursive:true,force:true});
  }
});

it.each([0, 1700000000000])(
  "restores legacy scope only from a prior activation (%i), including on restart",
  async (prior) => {
    const root = await mkdtemp(join(tmpdir(), "scope-"));
    const id = "12345678-4321-4321-8234-123456789abc";
    const host = { url: "http://127.0.0.1", apiURL: "http://127.0.0.1" };
    vi.mocked(localRequest).mockImplementation(async () => Response.json([]));
    try {
      await writeFile(
        join(root, "task-metrics.json"),
        JSON.stringify({
          url: "https://example.invalid/v1",
          link: "https://example.feishu.cn/base/sample?table=tblTest",
          key: "test",
        }),
      );
      if (prior)
        await writeFile(
          join(root, "task-metrics-activation.json"),
          JSON.stringify(prior),
        );
      await writeFile(
        join(root, "task-metrics-" + id + ".json"),
        JSON.stringify({ enabled: false, history: false }),
      );
      for (let i = 0; i < 2; i++) {
        const job = new MetricsScheduler(
          root,
          root,
          host,
          ["multica_csrf=x"],
          "test",
          async () => true,
        );
        try {
          await job.start();
          await job.open(id);
          expect(vi.mocked(settingsWindow).mock.calls.at(-1)![1]).toMatchObject(
            { since: prior, enabled: false },
          );
        } finally {
          job.stop();
        }
      }
    } finally {
      await rm(root, { recursive: true, force: true });
    }
  },
);
