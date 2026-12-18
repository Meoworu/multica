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
  url: "https://example.invalid/v1/workflows/run",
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
  snapshot: { traceId: issue, 阻塞次数: 0, 执行结果: "待自测" },
};
const row = {
  record_id: "r",
  fields: { traceId: [{ text: issue }], 阻塞次数: "0", 执行结果: "待自测" },
};
function setup(...pages: unknown[]) {
  const actions: string[] = [];
  const remote = gateway(
    preset,
    preset.url,
    new AbortController().signal,
    async (_, init) => {
      expect(init?.redirect).toBe("error");
      const { inputs } = JSON.parse(String(init?.body));
      actions.push(inputs.action_type);
      if (inputs.action_type === "add_records")
        expect(JSON.parse(inputs.dataList)).toEqual([c.snapshot]);
      const next = pages.shift();
      if (next instanceof Error) throw next;
      if (next instanceof Response) return next;
      return Response.json({
        data: { status: "succeeded", outputs: { result: next } },
      });
    },
  );
  const api = vi.fn(async (op: string, data?: Record<string, unknown>) => {
    actions.push(String(data?.result ?? op));
    return { ok: true };
  });
  return {
    actions,
    api,
    remote,
    send: (verify = false, active = true) =>
      deliver({ ...c, verify }, remote, api, async () => active),
  };
}
describe("task metrics", () => {
  it("binds gateway and limits the snapshot", () => {
    expect(columns).toHaveLength(23);
    expect(() =>
      destination(
        { ...preset, url: "https://other.invalid/workflows/run" },
        preset.url,
      ),
    ).toThrow();
    expect(() =>
      claimSchema.parse({ ...c, snapshot: { ...c.snapshot, logs: "private" } }),
    ).toThrow();
  });
  it("adds a deferred snapshot once after a failed lookup", async () => {
    const x = setup(new Error("offline"), [], {}, [row]);
    await x.send();
    await x.send();
    expect(x.actions.filter((a) => a === "add_records")).toHaveLength(1);
    expect(x.actions).not.toContain("update_records");
    expect(x.actions.at(-1)).toBe("sent");
  });
  it("persists intent before adding and reads back", async () => {
    const x = setup([], {}, [row]);
    await x.send();
    expect(x.actions).toEqual([
      "search_records",
      "intent",
      "dispatch",
      "add_records",
      "search_records",
      "sent",
    ]);
  });
  it("never adds again after a lost response", async () => {
    const x = setup([], new Error(), [], [row]);
    await x.send();
    await x.send(true);
    await x.send(true);
    expect(x.actions).toEqual([
      "search_records",
      "intent",
      "dispatch",
      "add_records",
      "verify",
      "search_records",
      "held",
      "search_records",
      "sent",
    ]);
  });
  it("checks all pages even after a match", async () => {
    const x = setup({ items: [row], has_more: true, page_token: "next" }, [
      row,
    ]);
    await x.send();
    expect(x.actions).toEqual(["search_records", "search_records", "held"]);
  });
  it("rejects malformed, partial and conflicting reads", async () => {
    for (const page of [
      {},
      { items: [], has_more: true },
      { items: [], total: 1, has_more: false },
      { items: [], total: "0", has_more: false },
      { items: [], has_more: "false" },
      { total: 0, result: { items: [], total: 1 } },
      { code: 1, items: [] },
      [{ ...row, fields: { traceId: issue } }],
    ]) {
      const x = setup(page);
      await x.send();
      expect(x.actions).toEqual([
        "search_records",
        Array.isArray(page) ? "held" : "retry",
      ]);
    }
  });
  it("rejects inconsistent totals across pages", async () => {
    for (const last of [
      { items: [], total: 2, has_more: false },
      { items: [row], total: 3, has_more: false },
    ]) {
      const x = setup(
        { items: [row], total: 2, has_more: true, page_token: "next" },
        last,
      );
      await x.send();
      expect(x.actions).toEqual(["search_records", "search_records", "retry"]);
    }
  });
  it("permits retry only after an explicit refusal", async () => {
    const x = setup([], new Response(null, { status: 403 }), [], {}, [row]);
    await x.send();
    expect(x.actions.at(-1)).toBe("rejected");
    await x.send();
    expect(x.actions.at(-1)).toBe("sent");
    const unknown = setup([], new Response(null, { status: 503 }));
    await unknown.send();
    expect(unknown.actions.at(-1)).toBe("verify");
  });
  it("does not write on lost access, missing acknowledgement or cancellation after reservation", async () => {
    for (const mode of ["denied", "invalid", "cancelled"]) {
      const x = setup([]);
      const api = async (op: string, data?: Record<string, unknown>) => {
        if (op === "dispatch") {
          expect(data?.issue).toBe(issue);
          if (mode === "denied") throw Error("forbidden");
          return { ok: false };
        }
        return x.api(op, data);
      };
      await deliver(
        c,
        x.remote,
        api,
        async () => mode !== "cancelled" || !x.actions.includes("intent"),
      );
      expect(x.actions).not.toContain("add_records");
      expect(x.actions).not.toContain("verify");
    }
  });
  it("does not send after shutdown", async () => {
    const x = setup();
    await x.send(false, false);
    expect(x.actions).toEqual([]);
  });
});

it("drains twenty tasks four at a time and retries only the five failed reads", async () => {
  const batch = Array.from({ length: 20 }, (_, i) => {
    const id = issue.slice(0, -2) + String(i).padStart(2, "0");
    return { ...c, issue: id, snapshot: { traceId: id } };
  });
  let concurrent = 0,
    peak = 0;
  const failed = new Set(batch.slice(0, 5).map((x) => x.issue));
  const writes = new Set<string>();
  const retries: string[] = [];
  const remote = {
    target: "test",
    async find(id: string) {
      concurrent++;
      peak = Math.max(peak, concurrent);
      await Promise.resolve();
      concurrent--;
      if (failed.has(id)) throw Error("offline");
      return writes.has(id) ? [{ id, fields: { traceId: id } }] : [];
    },
    async add(item: Claim) {
      if (writes.has(item.issue)) throw Error("duplicate");
      writes.add(item.issue);
    },
  };
  const received: string[] = [];
  async function scan(items: typeof batch) {
    let done = false;
    await drain(
      async (op, meta) => {
        if (op === "claim") {
          if (done) return [];
          done = true;
          return items;
        }
        if (op === "receipt") {
          if (meta?.result === "retry") retries.push(String(meta.issue));
          if (meta?.result === "sent") received.push(String(meta.issue));
        }
        return { ok: true };
      },
      remote,
      async () => true,
    );
  }
  await scan(batch);
  expect(peak).toBe(4);
  expect(new Set(retries)).toEqual(failed);
  expect(received).toHaveLength(15);
  failed.clear();
  await scan(batch.filter((item) => retries.includes(item.issue)));
  expect(new Set(received).size).toBe(20);
  expect(writes.size).toBe(20);
});
