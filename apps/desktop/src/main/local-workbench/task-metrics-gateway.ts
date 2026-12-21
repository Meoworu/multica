import { createHash } from "node:crypto";
import { z } from "zod";

export const columns = [
  "traceId",
  "任务名称",
  "需求",
  "PMO",
  "仓库",
  "开发者",
  "分支",
  "小队名称",
  "PMO物料员耗时",
  "产品经理耗时",
  "规格规划师耗时",
  "开发工程师耗时",
  "代码审查员耗时",
  "验收员耗时",
  "Agent累计执行耗时",
  "Agent执行总次数",
  "Review轮数",
  "阻塞次数",
  "阻塞原因",
  "验证方式",
  "创建时间",
  "结束时间",
  "执行结果",
];
export const presetSchema = z.object({
  url: z.string(),
  link: z.string(),
  key: z.string(),
  pmoBase: z.string().optional(),
});
export type Preset = z.infer<typeof presetSchema>;
export const claimSchema = z
  .object({
    issue: z.string().uuid(),
    lease: z.string().uuid(),
    revision: z.number().int(),
    verify: z.boolean(),
    workflow_version: z.string().optional(),
    writeMode: z.enum(["full", "minimal"]).optional(),
    digest: z.string().regex(/^[a-f0-9]{64}$/),
    snapshot: z.record(z.string(), z.union([z.string(), z.number().finite()])),
  })
  .refine(
    (c) =>
      c.snapshot.traceId === c.issue &&
      Object.keys(c.snapshot).every((k) => columns.includes(k)),
  );
export type Claim = z.infer<typeof claimSchema>;
type Row = { id: string; fields: Record<string, unknown> };

export function destination(config: Preset) {
  if (!URL.canParse(config.url)) throw Error("configuration");
  if (!URL.canParse(config.link)) throw Error("table");
  const url = new URL(config.url);
  const link = new URL(config.link);
  if (
    url.protocol !== "https:" ||
    url.username ||
    url.password ||
    url.search ||
    url.hash ||
    !/^\/v1(?:\/workflows\/run)?\/?$/.test(url.pathname) ||
    !config.key.trim() ||
    link.protocol !== "https:" ||
    link.username ||
    link.password ||
    !/(^|\.)feishu\.cn$/.test(link.hostname)
  )
    throw Error("configuration");
  const app = link.pathname.split("/").filter(Boolean).at(-1) ?? "";
  const table = link.searchParams.get("table") ?? "";
  if (!/^[a-zA-Z0-9_-]+$/.test(app) || !/^tbl[a-zA-Z0-9_-]+$/.test(table))
    throw Error("table");
  return {
    url: url.origin + "/v1/workflows/run",
    app,
    table,
    target: createHash("sha256")
      .update(JSON.stringify([url.origin, app, table]))
      .digest("hex"),
  };
}

export class WriteRejected extends Error {}
function recordId(value: unknown, depth = 0): string {
  if (depth > 6) return "";
  if (typeof value === "string") {
    let nested: unknown;
    try {
      nested = JSON.parse(value);
    } catch {
      return "";
    }
    return recordId(nested, depth + 1);
  }
  if (Array.isArray(value))
    return value.length === 1 ? recordId(value[0], depth + 1) : "";
  if (!value || typeof value !== "object") return "";
  const v = Object.fromEntries(Object.entries(value));
  if (
    v.error ||
    v.success === false ||
    v.success === "false" ||
    (v.code != null && v.code !== 0)
  )
    throw Error("gateway");
  const nestedID = recordId(
    v.records ?? v.record ?? v.result ?? v.data ?? v.json,
    depth + 1,
  );
  const id = typeof v.record_id === "string" ? v.record_id.trim() : "";
  if (id && nestedID && id !== nestedID) throw Error("gateway");
  return id || nestedID;
}

type Page = { rows: Row[]; next: string; total?: number };
function page(input: unknown, level = 0): Page {
  if (level > 8) throw Error("response");
  if (typeof input === "string") return page(JSON.parse(input), level + 1);
  if (Array.isArray(input)) {
    if (input.length === 1 && !input[0]?.fields)
      return page(input[0], level + 1);
    const rows = input.map((item) => {
      const id = item?.record_id ?? item?.recordId ?? item?.id;
      if (typeof id !== "string" || !id || !item?.fields) throw Error("record");
      return { id, fields: item.fields };
    });
    return { rows, next: "" };
  }
  if (!input || typeof input !== "object") throw Error("response");
  const v: Record<string, unknown> = Object.fromEntries(Object.entries(input));
  if (v.code !== undefined && v.code !== 0) throw Error("status");
  const nested =
    v.records ?? v.items ?? v.json ?? v.result ?? v.data ?? v.text ?? v.body;
  const result =
    nested === undefined && v.total === 0 && v.has_more === false
      ? { rows: [], next: "" }
      : page(nested, level + 1);
  if (v.has_more !== undefined && typeof v.has_more !== "boolean")
    throw Error("pagination");
  if (v.has_more === true) {
    if (
      typeof v.page_token !== "string" ||
      !v.page_token ||
      (result.next && result.next !== v.page_token)
    )
      throw Error("pagination");
    result.next = v.page_token;
  } else if (
    (v.has_more === false && result.next) ||
    (v.has_more === undefined && v.page_token)
  ) {
    throw Error("pagination");
  }
  if (v.total !== undefined) {
    if (
      typeof v.total !== "number" ||
      !Number.isSafeInteger(v.total) ||
      v.total < 0 ||
      (result.total !== undefined && result.total !== v.total)
    )
      throw Error("total");
    result.total = v.total;
  }
  return result;
}

export function gateway(config: Preset, signal: AbortSignal, request = fetch) {
  const { app, table, target, url } = destination(config);
  async function send(inputs: Record<string, string>) {
    const res = await request(url, {
      method: "POST",
      redirect: "error",
      credentials: "omit",
      signal: AbortSignal.any([signal, AbortSignal.timeout(12000)]),
      headers: {
        "Content-Type": "application/json",
        Authorization: "Bearer " + config.key,
      },
      body: JSON.stringify({
        inputs: {
          app_token: app,
          table_id: table,
          view_id: new URL(config.link).searchParams.get("view") ?? "",
          table_name: "",
          field_names: "",
          sort: "",
          filter: "",
          dataList: "",
          page_token: "",
          ...inputs,
        },
        response_mode: "blocking",
        user: "multica-local",
      }),
    });
    if ([401, 403, 429].includes(res.status))
      throw new WriteRejected(res.status === 429 ? "rate_limited" : "auth");
    if (!res.ok) throw Error("network");
    const body = await res.json().catch(() => {
      throw Error("response");
    });
    const out = body?.data?.outputs;
    // Qdify can embed a Feishu plugin failure in a successful HTTP response.
    // Only expose the recognized code, never the raw plugin message.
    const failure = body?.data?.error;
    if (
      inputs.action_type === "search_records" &&
      (String(out?.code) === "1254302" ||
        String(failure?.code) === "1254302" ||
        (typeof failure === "string" &&
          /["']code["']\s*:\s*["']?1254302["']?\s*[,}]/.test(failure)))
    )
      throw Error("feishu_1254302");
    if (
      [body?.success, body?.data?.success].some(
        (s) => s === false || s === "false",
      ) ||
      body?.error ||
      body?.data?.error ||
      (body?.code && body.code !== 0) ||
      (body?.bstatus?.code ?? 0) !== 0 ||
      ![0, "succeeded"].includes(body?.data?.status ?? 0)
    )
      throw Error("gateway");
    if (
      out?.code === "FieldNameNotFound" &&
      out.success === false &&
      !out.record_id &&
      !out.records &&
      !out.data &&
      !out.result &&
      !out.json
    )
      throw new WriteRejected("optional_column");
    if (
      out?.error ||
      (out?.code ?? 0) !== 0 ||
      (out?.success !== undefined && ![true, "true"].includes(out.success))
    )
      throw Error("gateway");
    if (inputs.action_type === "add_records") {
      const id = recordId(out);
      if (!id && out?.success !== true && out?.success !== "true")
        throw Error("unknown_write");
      return { record_id: id };
    }
    return out ?? body?.data ?? body;
  }
  return {
    target,
    async test() {
      const payload = await send({ action_type: "search_records" });
      try {
        const result = page(payload);
        if (
          result.total !== undefined &&
          !result.next &&
          result.rows.length !== result.total
        )
          throw Error("partial");
      } catch {
        throw Error("response");
      }
    },
    async find(id: string, claim?: Claim) {
      const rows: Row[] = [];
      const tokens = new Set<string>();
      let token = "";
      let total: number | undefined;
      do {
        if (tokens.has(token) || tokens.size >= 100) throw Error("pagination");
        tokens.add(token);
        const p = page(
          await send({
            action_type: "search_records",
            page_token: token,
            field_names: JSON.stringify(matchKeys(claim)),
            filter: JSON.stringify({
              conjunction: "and",
              conditions: [
                { field_name: "traceId", operator: "is", value: [id] },
              ],
            }),
          }),
        );
        if (p.total !== undefined) {
          if (total !== undefined && total !== p.total)
            throw Error("inconsistent total");
          total = p.total;
        }
        if (claim && claim.workflow_version !== "general-v1" && p.rows.some((row) => matches(row, claim))) return p.rows;
        rows.push(...p.rows);
        if (
          total !== undefined &&
          (p.next ? rows.length >= total : rows.length !== total)
        )
          throw Error("partial");
        token = p.next;
      } while (token);
      if (claim?.workflow_version === "general-v1" &&
          (rows.length > 1 || rows.some(row => !matches(row, claim))))
        throw Error("lookup_failed");
      return rows;
    },
    async add(c: Claim, minimal = c.writeMode === "minimal") {
      const item = claimSchema.parse(c);
      if (item.verify) throw Error("unverified");
      const snapshot = { ...item.snapshot };
      if (traceOnly(item)) {
        delete snapshot.PMO;
        delete snapshot["需求"];
      }
      const { traceId, PMO } = snapshot;
      const result = await send({
        action_type: "add_records",
        dataList: JSON.stringify([minimal ? { traceId, PMO } : snapshot]),
      });
      return String(result.record_id);
    },
  };
}

export function traceOnly(c: Claim) {
  return c.workflow_version === "general-v1" &&
    (c.snapshot.PMO == null || c.snapshot.PMO === "");
}

function matchKeys(c?: Claim) {
  return c && traceOnly(c) ? ["traceId"] : ["traceId", "PMO"];
}

export function matches(row: Row, c: Claim) {
  return matchKeys(c).every((k) => {
    let value = row.fields[k];
    if (Array.isArray(value))
      value = value.map((x) => (typeof x === "string" ? x : x?.text)).join("");
    return typeof value === "string" && value === c.snapshot[k];
  });
}
