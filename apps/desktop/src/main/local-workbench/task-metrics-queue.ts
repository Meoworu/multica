import { parseWithFallback } from "@multica/core/api/schema";
import { z } from "zod";
import { claimEnvelope, type gateway } from "./task-metrics-gateway";
import { developer, deliver, type LocalAPI } from "./task-metrics-sender";

const count = z.number().int().nonnegative();
const member = z.object({ issue: z.string().uuid(), revision: count });
const row = member.extend({
  identifier: z.string().nullish(),
  title: z.string(),
  project: z.string().nullish(),
  triggered: z.number().nullish(),
  result: z.string(),
  status: z.string(),
  attempted: z.number().nullish(),
  reason: z.string().nullish(),
});
const queueSchema = z.object({
  rows: z.array(row).max(20),
  total: count,
  pending: count,
  failed: count,
  sending: count,
  sendable: count,
  historyCount: count,
  last: z.number().nullish(),
  reason: z.string().nullish(),
  maintenance: z
    .object({
      bytes: count,
      oldest: z.number().nullish(),
      last: z.number().nullish(),
      result: z.string(),
      warning: z.boolean(),
    })
    .optional(),
});
export type Progress = {
  total: number;
  sent: number;
  retry: number;
  skipped: number;
  running: boolean;
};
export type QueueAccess = (op: string, value: string) => Promise<unknown>;

export async function readQueue(
  api: LocalAPI,
  op: string,
  value: string,
  since: number,
  target: string,
  progress?: Progress,
  pmoBase?: string,
) {
  if (op === "preview") {
    const issue = z.string().uuid().parse(value);
    return z
      .record(z.string(), z.union([z.number(), z.string()]))
      .parse(
        await api("preview", { issue, developer: await developer(), pmoBase }),
      );
  }
  if (op === "cleanup-preview") {
    return z
      .object({
        token: z.string().uuid(),
        bytes: count,
        rows: z.array(
          z.object({ title: z.string(), issue: z.string().uuid() }),
        ),
      })
      .parse(await api(op, {}));
  }
  if (op === "cleanup-confirm") {
    return z
      .object({ removed: count, skipped: count })
      .parse(await api(op, { token: z.string().uuid().parse(value) }));
  }
  const page = z.coerce.number().int().positive().parse(value);
  const skipUsage = op === "poll" || op === "page";
  const query = new URLSearchParams({
    since: String(since),
    page: String(page),
    target,
  });
  if (skipUsage) query.set("skipUsage", "1");
  const q = parseWithFallback<z.infer<typeof queueSchema> | null>(
    await api("queue?" + query.toString()),
    queueSchema,
    null,
    { endpoint: "local.metrics.queue" },
  );
  if (!q) throw Error("queue");
  return { ...q, sendable: target ? q.sendable : 0, progress };
}

export async function candidates(
  api: LocalAPI,
  scope: Record<string, unknown> = {},
) {
  return z.array(member).parse(await api("candidates", scope));
}

export async function manualBatch(
  api: LocalAPI,
  remote: ReturnType<typeof gateway>,
  active: () => Promise<boolean>,
  progress: Progress,
  frozen?: z.infer<typeof member>[],
) {
  const members = frozen ?? (await candidates(api));
  progress.total = members.length;
  const name = await developer();
  for (let start = 0; start < members.length; start += 20) {
    if (!(await active())) break;
    const group = members.slice(start, start + 20);
    const claims = z
      .array(claimEnvelope)
      .max(group.length)
      .parse(await api("claim", { members: group, developer: name }));
    const expected = new Map(group.map((m) => [m.issue, m.revision]));
    for (const claim of claims) {
      if (expected.get(claim.issue) !== claim.revision) throw Error("scope");
      expected.delete(claim.issue);
    }
    progress.skipped += expected.size;
    const worker = async () => {
      while (claims.length) {
        const item = claims.shift();
        if (item) {
          const result = await deliver(item, remote, api, active).catch(
            () => "retry" as const,
          );
          progress[result]++;
        }
      }
    };
    await Promise.all(Array.from({ length: 4 }, worker));
  }
}
