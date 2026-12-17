import { z } from "zod";
import { parseWithFallback } from "./schema";

const text = z.string().nullish().transform((value) => value ?? "");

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
  status: text,
  phase: text,
  blocked_reason: text,
  owner: text,
  active_task_id: text,
  state: z.object({
    diff: text, old_issue: text, old_run: text, commit: text,
    role_key: text,
    candidate_tree: text,
    head: text,
    acceptance_result: text,
  }),
});

export type Demand = z.infer<typeof demandSchema>;
export type DemandOperation = "start" | "decision" | "resume" | "cancel";
export type DemandInput = Record<string, string | number | boolean | {pmo: string; branch: string}>;

export function parseDemand(raw: unknown, workspaceId: string, issueId: string) {
  if (raw === null) return null;
  const item = parseWithFallback<Demand | null>(raw, demandSchema, null, { endpoint: "issues/demand" });
  if (!item || item.workspace_id !== workspaceId || item.issue_id !== issueId) {
    throw new Error("invalid_demand_response");
  }
  return item;
}
