import { z } from "zod";
import { parseWithFallback } from "./schema";

const text = z
  .string()
  .nullish()
  .transform((value) => value ?? "");

const manualSchema = z.object({
  stage: z.string(),
  summary: z
    .object({
      paths: z.record(z.string(), z.array(z.number().int()).length(4)),
      totals: z.array(z.number().int()).length(4),
      disabled: z.record(z.string(), z.string()),
    })
    .optional(),
  round: z.number().int().default(0),
  service: z.boolean().default(false),
  digest: text,
  report_digest: text,
  reason: text,
  pending: z.array(z.string()).default([]),
  paths: z
    .array(
      z.object({
        id: z.string(),
        name: z.string(),
        precondition: text,
        attachment: text,
        source_round: z.number().int().optional(),
        steps: z.array(z.string()),
        assertions: z.array(
          z.object({
            id: z.string(),
            expected: z.string(),
            required: z.boolean().default(true),
            sources: z.array(z.string()),
            result: text,
            actual: text,
          }),
        ),
      }),
    )
    .default([]),
});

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
    manual: manualSchema.optional(),
    question: text,
    question_id: text,
    tech_doc_url: text,
    source_revision: z.number().int().nonnegative().default(0),
    diff: text,
    old_issue: text,
    old_run: text,
    commit: text,
    role_key: text,
    candidate_tree: text,
    head: text,
    acceptance_result: text,
  }),
});

export type Demand = z.infer<typeof demandSchema>;
export type DemandOperation = "start" | "decision" | "resume" | "cancel";
export type DemandInput = Record<
  string,
  string | string[] | number | boolean | { pmo: string; branch: string; tech_doc_url?: string }
>;

export function parseDemand(
  raw: unknown,
  workspaceId: string,
  issueId: string,
) {
  if (raw === null) return null;
  const item = parseWithFallback<Demand | null>(raw, demandSchema, null, {
    endpoint: "issues/demand",
  });
  if (!item || item.workspace_id !== workspaceId || item.issue_id !== issueId) {
    throw new Error("invalid_demand_response");
  }
  return item;
}
