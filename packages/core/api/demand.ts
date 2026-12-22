import { z } from "zod";
import { parseWithFallback } from "./schema";
import { materialStateSchema } from "./demand-materials";
import type { MaterialChange } from "./demand-materials";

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

const entrySchema = z.object({
  squad_id: z.string().uuid(),
  entry: z.enum(["general","direct",""]),
  available: z.boolean(),
  reason: text,
});

export function parseDemandEntry(raw: unknown, squadId: string) {
  const item = parseWithFallback<z.infer<typeof entrySchema> | null>(
    raw, entrySchema, null, { endpoint: "issues/demand/entry" },
  );
  if (!item || item.squad_id !== squadId) throw new Error("invalid_demand_entry");
  return item;
}

const generalSchema = z.object({
  summary: text,
  next: text,
  risks: text,
  feedback: text,
  unverified: text,
  review: text,
  verdict: text,
  report_digest: text,
  timing_incomplete: z.boolean().default(false),
  history: z.array(z.object({phase:text, summary:text})).nullish().transform(rows => rows ?? []),
  evidence: z.array(z.object({
    acceptance_id:text, task_id:text, result:text, detail:text,
  })).nullish().transform(rows => rows ?? []),
});

export const demandSchema = z.object({
  id: z.string().uuid(),
  actor_id: text,
  workflow_version: z.string().optional(),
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
    materials: materialStateSchema.optional().catch(undefined),
    general: generalSchema.optional(),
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
export type GeneralDecision =
  | { choice: "accept" }
  | { choice: "revise"; revision_kind: "requirement" | "defect"; note: string };

export type DemandOperation = "start" | "decision" | "resume" | "cancel";
export type DemandInput = MaterialChange | Record<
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
