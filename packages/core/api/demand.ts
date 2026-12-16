import { z } from "zod";
import { parseWithFallback } from "./schema";

const text = z.string().nullish().transform((value) => value ?? "");
const history = z.array(z.object({ sha: z.string().min(1), author: z.string().min(1), title: z.string().min(1) }));

export const demandSchema = z.object({
  id: z.string().uuid(),
  actor_id: text,
  issue_id: z.string().uuid(),
  workspace_id: z.string().uuid(),
  resource_id: text,
  daemon_id: text,
  run_id: text,
  revision: z.number().int().positive(),
  round: z.number().int().positive(),
  pmo: text,
  branch: text,
  remote: text,
  status: text,
  phase: text,
  blocked_reason: text,
  owner: text,
  preview: z.boolean().optional(),
  active_task_id: text,
  state: z.object({
    worktree: text,
    role_key: text,
    candidate_tree: text,
    head: text,
    report_digest: text,
    final_digest: text,
    publish_scope: text,
    reconfirmed_commit: text,
    history: history.nullish().catch(null),
    acceptance: text,
    acceptance_result: text,
    needs_input: z.boolean().optional(),
    manifest_digest: text,
    receipt: z.object({ pushedCommit: text, betaTaskId: text }).nullish(),
  }),
});

export type Demand = z.infer<typeof demandSchema>;
export type DemandOperation = "start" | "takeover" | "decision" | "resume" | "cancel";
export type DemandInput = Record<string, string | number | boolean>;

export function parseDemand(raw: unknown, workspaceId: string, issueId: string) {
  if (raw === null) return null;
  const item = parseWithFallback<Demand | null>(raw, demandSchema, null, { endpoint: "issues/demand" });
  if (!item || item.workspace_id !== workspaceId || item.issue_id !== issueId) {
    throw new Error("invalid_demand_response");
  }
  return item;
}

const archive = z.array(z.object({
  relative_path: z.string(),
  sha256: z.string().regex(/^[0-9a-f]{64}$/),
  attachment_id: z.string().uuid(),
  size_bytes: z.number().int().nonnegative(),
}));

export function parseDemandArchive(raw: unknown) {
  return parseWithFallback<z.infer<typeof archive>>(raw, archive, [], { endpoint: "issues/demand/archive" });
}

const phases = new Set(["prepare","materials","specify","plan","tasks","implementation","implement","sync_docs","changed_lines","review","acceptance","manual","automation","confirm","deliver","archive","release"]);
export function canChangeDemand(item: Demand) {
  return phases.has(item.phase) && ["preparing","ready","active","awaiting_user","delivering","archiving","archived","blocked","cancelled_retained"].includes(item.status);
}

export function canPublishDemand(item: Demand, includeHistory: boolean) {
  const s = item.state;
  const digest = /^[0-9a-f]{64}$/;
  const sha = /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/;
  return item.preview === false && item.phase === "confirm" && item.status === "awaiting_user" &&
    !item.active_task_id && !!item.run_id && !!item.remote && !!item.branch &&
    s.acceptance_result === "passed" && ["manual","automation"].includes(s.acceptance) &&
    sha.test(s.head) && sha.test(s.candidate_tree) &&
    [s.final_digest,s.report_digest,s.publish_scope].every(value => digest.test(value)) &&
    s.history != null && s.history.every(row => sha.test(row.sha)) && (!s.history.length || includeHistory);
}
