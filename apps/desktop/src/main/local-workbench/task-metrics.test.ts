// @vitest-environment node
import { describe, it, expect, vi } from "vitest";
import {
  destination,
  gateway,
  claimSchema,
  columns,
  type Claim,
} from "./task-metrics-gateway";
import { deliver, drain } from "./task-metrics-sender";

const preset = {
  url: "https://example.invalid/v1/",
  link: "https://example.feishu.cn/base/sample?table=tblTest",
  key: "test",
};
const issue = "12345678-4321-4321-8234-123456789abc";
const c: Claim = {
  issue,
  lease: issue,
  verify: false,
  revision: 1,
  digest: "a".repeat(64),
  snapshot: { traceId: issue, PMO: "FD-123", 阻塞次数: 0 },
};
const row = {
  record_id: "r",
  fields: { traceId: [{ text: issue }], PMO: "FD-123" },
};
const success = { data: { outputs: { success: true } } };
function setup(...pages: unknown[]) {
  const actions: string[] = [];
  const requests: Record<string, string>[] = [];
  const remote = gateway(
    preset,
    new AbortController().signal,
    async (url, init) => {
      expect(url).toBe("https://example.invalid/v1/workflows/run");
      expect(init?.redirect).toBe("error");
      const { inputs } = JSON.parse(String(init?.body));
      actions.push(inputs.action_type);
      requests.push(inputs);
      const p = pages.shift();
      if (p instanceof Error) throw p;
      if (p instanceof Response) return p;
      return Response.json(p);
    },
  );
  const api = vi.fn(async (op: string, data?: Record<string, unknown>) => {
    actions.push(String(data?.result ?? op));
    return { ok: true };
  });
  return {
    actions,
    requests,
    api,
    remote,
    send: (claim = c) => deliver(claim, remote, api, async () => true),
  };
}
describe("metrics delivery", () => {
  it("normalizes the URL without a preset and rejects invalid destinations", () => {
    expect(columns).toHaveLength(23);
    for (const path of ["v1", "v1/", "v1/workflows/run/"])
      expect(
        destination({ ...preset, url: "https://other.invalid/" + path }).url,
      ).toBe("https://other.invalid/v1/workflows/run");
    for (const url of [
      "http://x/v1",
      "https://x/y",
      "https://user@x/v1",
      "https://x/v1?a=1",
    ])
      expect(() => destination({ ...preset, url })).toThrow();
    expect(() =>
      claimSchema.parse({ ...c, snapshot: { ...c.snapshot, logs: "secret" } }),
    ).toThrow();
  });
  it("probes without business fields or filters", async () => {
    const x = setup({ data: { outputs: { items: [], total: 0 } } });
    await x.remote.test();
    expect(x.requests).toMatchObject([
      { action_type: "search_records", field_names: "", filter: "" },
    ]);
  });
  it("reports Feishu access denial without exposing plugin diagnostics", async () => {
    const x = setup({
      data: {
        status: "failed",
        error:
          "feishu_base error details: {'code': 1254302, 'msg': 'Permission denied. private-data'}",
        outputs: {},
      },
    });
    await expect(x.remote.test()).rejects.toThrow(/^feishu_1254302$/);
    expect(x.actions).toEqual(["search_records"]);
    await expect(
      setup({ data: { outputs: { code: 1254302 } } }).remote.test(),
    ).rejects.toThrow(/^feishu_1254302$/);
    await expect(
      setup({
        data: { status: "failed", error: "request id 1254302" },
      }).remote.test(),
    ).rejects.toThrow(/^gateway$/);
  });
  it("distinguishes malformed responses and access failures without leaking data", async () => {
    await expect(
      setup(new Response("untrusted")).remote.test(),
    ).rejects.toThrow("response");
    await expect(
      setup(new Response("", { status: 403 })).remote.test(),
    ).rejects.toThrow("auth");
    await expect(
      setup({ data: { outputs: { code: 123 } } }).remote.test(),
    ).rejects.toThrow("gateway");
    await expect(
      setup({ data: { outputs: { items: [], total: 7 } } }).remote.test(),
    ).rejects.toThrow("response");
  });
  it("matches by trace despite changed PMO", async () => {
    const x = setup([
      { ...row, fields: { traceId: issue, PMO: "other" } },
      row,
      row,
    ]);
    await x.send();
    expect(x.actions).toEqual(["search_records", "sent"]);
    expect(JSON.parse(x.requests[0].field_names)).toEqual(["traceId"]);
  });
  it("follows pages until the first match", async () => {
    const x = setup({ items: [], has_more: true, page_token: "next" }, [row]);
    await x.send();
    expect(x.actions).toEqual(["search_records", "search_records", "sent"]);
  });
  it("rechecks after a failed lookup and only then writes",async()=>{
    for(const p of [new Error(),{},{items:[],total:1}]){
      const x=setup(p,[],success);
      await x.send();
      expect(x.actions).toEqual(["search_records","retry"]);
      await x.send();
      expect(x.actions.slice(2)).toEqual(["search_records","intent","dispatch","add_records","sent"]);
    }
  });
  it("requires positive write evidence and deduplicates after retry", async () => {
    for (const p of [
      new Error(),
      {},
      { data: { status: "succeeded" } },
      { data: { outputs: { record_id: "r", success: false } } },
      {
        data: {
          outputs: {
            record_id: "r",
            success: true,
            result: { error: "failure" },
          },
        },
      },
      {
        data: {
          outputs: {
            record_id: "r",
            code: "FieldNameNotFound",
            success: false,
          },
        },
      },
      { success: false, data: { outputs: { success: true } } },
      { data: { outputs: { success: true, result: '{"success":false}' } } },
      { data: { outputs: { success: true, error: "failed" } } },
    ]) {
      const x = setup([], p, [row]);
      await x.send();
      expect(x.actions.at(-1)).toBe("retry");
      await x.send();
      expect(x.actions.slice(-2)).toEqual(["search_records", "sent"]);
    }
  });
  it("handles explicit optional field refusal and minimal mode", async () => {
    const x = setup(
      [],
      { data: { outputs: { success: false, code: "FieldNameNotFound" } } },
      { data: { outputs: { record_id: "r" } } },
    );
    await x.send();
    expect(x.actions.at(-1)).toBe("sent");
    const y = setup([], success);
    await y.send({ ...c, writeMode: "minimal" });
    for (const z of [x, y])
      expect(JSON.parse(z.requests.at(-1)!.dataList)).toEqual([
        { traceId: issue },
      ]);
  });
  it("blocks missing fields, cancelled or denied dispatches", async () => {
    const x = setup([], []);
    for(const traceId of [""," ",issue.replace("abc","abd")]) expect(claimSchema.safeParse({...c,snapshot:{traceId}}).success).toBe(false);
    await deliver(
      c,
      x.remote,
      async () => ({ ok: false }),
      async () => true,
    );
    await deliver(
      c,
      x.remote,
      x.api,
      async () => !x.actions.includes("intent"),
    );
    expect(x.actions).not.toContain("add_records");
  });
  it("uses at most four workers", async () => {
    let n = 0,
      peak = 0;
    const x = setup();
    let done = false;
    await drain(
      async (op) => {
        if (op !== "claim") return { ok: true };
        if (done) return [];
        done = true;
        return Array(20).fill(c);
      },
      {
        ...x.remote,
        find: async () => {
          peak = Math.max(peak, ++n);
          await Promise.resolve();
          n--;
          return [{ id: "r", fields: row.fields }];
        },
      },
      async () => true,
    );
    expect(peak).toBe(4);
  });
});

it("freezes 24 members and counts skipped rows without reclaiming failures", async () => {
  const { manualBatch } = await import("./task-metrics-queue");
  const members = Array.from({ length: 24 }, (_, i) => ({
    issue: issue.slice(0, -2) + String(i).padStart(2, "0"),
    revision: 1,
  }));
  const sizes: number[] = [];
  const x = setup();
  const progress = { total: 0, sent: 0, skipped: 0, retry: 0, running: true };
  const remote = {
    ...x.remote,
    find: async (id: string) => [
      { id, fields: { traceId: id, PMO: "FD-123" } },
    ],
  };
  await manualBatch(
    async (op, args) => {
      if (op === "candidates") return members;
      if (op === "claim") {
        const group = args?.members as typeof members;
        sizes.push(group.length);
        return group.slice(1).map((m) => ({
          ...c,
          ...m,
          snapshot: { traceId: m.issue, PMO: "FD-123" },
        }));
      }
      return { ok: true };
    },
    remote,
    async () => true,
    progress,
  );
  expect(sizes).toEqual([20, 4]);
  expect(progress).toMatchObject({ total: 24, sent: 22, skipped: 2, retry: 0 });
});

it("recovers a committed local receipt without another remote write", async () => {
  const x = setup([], success);
  const result = await deliver(
    c,
    x.remote,
    async (op) => {
      if (op === "receipt") throw Error("lost response");
      if (op === "outcome?issue=" + issue)
        return { status: "sent", revision: c.revision };
      return { ok: true };
    },
    async () => true,
  );
  expect(result).toBe("sent");
  expect(x.actions).toEqual(["search_records", "add_records"]);
});

it("stops a cancelled batch after dispatch authorization", async () => {
  const x = setup([], success);
  await deliver(
    c,
    x.remote,
    x.api,
    async () => !x.actions.includes("dispatch"),
  );
  expect(x.actions).not.toContain("add_records");
});

it("skips storage scans on progress polls and page changes only", async () => {
  const { readQueue } = await import("./task-metrics-queue");
  const rows = {
    total: 0,
    pending: 0,
    sending: 0,
    failed: 0,
    sendable: 0,
    rows: [],
    historyCount: 0,
  };
  const maintenance = { bytes: 42, result: "ok", warning: false };
  const api = vi.fn(async (path: string) =>
    path.includes("skipUsage=1") ? rows : { ...rows, maintenance },
  );
  for (const op of ["list", "poll", "page", "list"]) {
    const result = await readQueue(api, op, "2", 123, "a".repeat(64));
    expect(result).toMatchObject(rows);
    expect("maintenance" in result ? result.maintenance : undefined).toEqual(
      op === "list" ? maintenance : undefined,
    );
  }
});

describe("general task metrics", () => {
  const general = () => claimSchema.parse({...c, workflow_version:"general-v1", snapshot:{traceId:issue}});
  it("recovers an unknown general write on the next scan without a second insert", async () => {
    for (const writeMode of ["full", "minimal"] as const) {
      const claim = { ...general(), writeMode };
      const x = setup([], new Error("response lost"), [
        { record_id: "saved", fields: { traceId: issue } },
      ]);
      expect(await x.send(claim)).toBe("retry");
      expect(x.api).toHaveBeenLastCalledWith(
        "receipt",
        expect.objectContaining({ reason: "unknown_write" }),
      );
      expect(await x.send({ ...claim, verify: true })).toBe("sent");
      expect(x.actions).toEqual([
        "search_records", "intent", "dispatch", "add_records", "retry",
        "search_records", "sent",
      ]);
      expect(JSON.parse(x.requests[1].dataList)).toEqual([{ traceId: issue }]);
    }
  });
  it("deduplicates by trace without requiring PMO", async () => {
    const x = setup([{...row,fields:{traceId:issue}}]);
    await x.send(general());
    expect(x.actions).toEqual(["search_records","sent"]);
    expect(JSON.parse(x.requests[0].field_names)).toEqual(["traceId"]);
  });
  it("never writes after failed lookup, conflicting records or partial pages",async()=>{
    for(const page of [new Error(),{},{items:[],total:1}]){
      const x=setup(page,success);
      await x.send(general());
      expect(x.actions).toEqual(["search_records","retry"]);
    }
    const x=setup([{...row,fields:{traceId:issue,PMO:"other"}}],success);
    await x.send({...c,workflow_version:"general-v1"});
    expect(x.actions).toEqual(["search_records","sent"]);
  });
  it("allows all workflows to omit PMO",async()=>{
    for(const writeMode of ["full","minimal"] as const){
      const x=setup([],success);
      await x.send({...general(),writeMode});
      expect(JSON.parse(x.requests[1].dataList)).toEqual([{traceId:issue}]);
    }
    for(const workflow_version of [undefined,"future"]){
      const x=setup([],success);
      await x.send({...general(),workflow_version});
      expect(x.actions.at(-1)).toBe("sent");
    }
    const y=setup([]);
    await y.send({...general(),verify:true});
    expect(y.actions).toEqual(["search_records"]);
  });
});

it("isolates invalid traces while processing another task with the same PMO",async()=>{
  const x=setup([],success);
  const id=issue.replace("abc","abd");
  const batch=[{...c,snapshot:{traceId:""}},{...c,issue:id,snapshot:{...c.snapshot,traceId:id}}];
  await drain(async(op,args)=>op==="claim"?batch.splice(0):x.api(op,args),x.remote,async()=>true);
  expect(x.actions.filter(a=>a==="add_records")).toHaveLength(1);
  expect(JSON.parse(x.requests.at(-1)!.dataList)).toEqual([{...c.snapshot,traceId:id}]);
  expect(x.api).toHaveBeenCalledWith("receipt",expect.objectContaining({reason:"invalid_trace"}));
});

it("does not treat a failed verification as permission to write",async()=>{
  const x=setup(new Error("timeout"));
  await x.send({...c,verify:true});
  expect(x.actions).toEqual(["search_records","retry"]);
  expect(x.api).toHaveBeenCalledWith("receipt",expect.objectContaining({reason:"lookup_failed"}));
});

it.each([{ success: false }, { error: "timeout" }, { status: "failed" }])(
  "rechecks nested lookup failure %j before writing",
  async (failure) => {
    const x = setup(
      { data: { outputs: { json: [{ ...failure, records: [] }] } } },
      { data: { outputs: { records: [row] } } },
    );
    expect(await x.send()).toBe("retry");
    expect(x.actions).toEqual(["search_records", "retry"]);
    expect(x.api).toHaveBeenCalledWith(
      "receipt",
      expect.objectContaining({ reason: "lookup_failed" }),
    );
    expect(await x.send()).toBe("sent");
    expect(x.actions).toEqual([
      "search_records",
      "retry",
      "search_records",
      "sent",
    ]);
  },
);
