import { AgentQuestionItemSchema } from "./schemas";
import type { AgentQuestionAnswerItem } from "../types/comment";
import { z } from "zod";
import { parseWithFallback } from "./schema";
import { materialStateSchema } from "./demand-materials";
import type { MaterialChange } from "./demand-materials";

const text = z
  .string()
  .nullish()
  .transform((value) => value ?? "");

const draftPath=z.object({
 path_id:z.string(),choice:z.enum(["","pass","fail","skip","partial"]),
 reason:z.string().optional(),remaining_passed:z.boolean().optional(),
 exceptions:z.array(z.object({assertion_id:z.string(),result:z.enum(["failed","unverified","skipped"]),actual:z.string(),attachment_ids:z.array(z.string()).optional()})).optional()
})
const manualSchema = z.object({
  recorded: z.boolean().optional(),
  available_actions: z.array(z.string()).optional(),
 draft_revision:z.number().int().optional(),
 draft:z.array(draftPath).optional(),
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
            expected: z.string(), depends:z.array(z.string()).optional(),attachment_ids:z.array(z.string()).optional(),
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

const analysisSchema=z.object({
 gate_passed:z.boolean().optional(), gate_reason:z.string().optional(),
 artifact_digest:z.string(), findings_digest:z.string(),
 findings:z.array(z.object({id:z.string(),level:z.string(),location:z.string(),impact:z.string(),suggestion:z.string()}))
})
const historySchema=z.array(z.object({seq:z.number(),at:z.string(),detail:z.object({
 app_version:text,daemon_version:text,event:z.string(),stage:text,result:text,before:text,after:text,role:text,release:text,run:text,task:text,question_id:text,attempt:z.number(),epoch:z.number()
})}))
export function parseConfirmationHistory(raw:unknown){
 return parseWithFallback<z.infer<typeof historySchema>>(raw,historySchema,[],{endpoint:"issues/demand/history"})
}
export const demandSchema = z.object({
  id: z.string().uuid(),
  actor_id: text,
  can_answer: z.boolean().optional(),
  receipt_pending: z.boolean().optional(),
  access_reason: z.string().optional(),
  notification_status: z.string().optional(),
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
  preparation: z.object({
    actual_directory: text, actual_branch: text, head: text, reason: text,
  }).nullish().catch(null),
  status: text,
  phase: text,
  blocked_reason: text,
  owner: text,
  active_task_id: text,
  state: z.object({
    authorization_id:text, actual_directory:text,
    interaction:z.boolean().optional(), upgrade_required:z.boolean().optional(),
    confirm_version:z.number().optional(),
    confirmation:z.object({questions:z.array(AgentQuestionItemSchema).min(1).max(4).optional(),question_digest:z.string().optional(),analysis:analysisSchema.optional()}).optional(),
    decisions:z.record(z.string(),z.enum(["fix","ignore"])).optional(),
    materials: materialStateSchema.optional().catch(undefined),
    general: generalSchema.optional(),
    ui_session:z.object({
      session_id:z.string().uuid(),round:z.number().int().positive(),candidate:z.string(),
      prompt:z.object({id:z.string(),step:z.enum(["login-confirmation","selection","report"]),device:z.string(),
        lines:z.array(z.string()),actions:z.array(z.string()),cases:z.record(z.string(),z.string()).optional(),
        report_digest:z.string().optional()}).optional()
    }).optional(),
    manual: manualSchema.optional(),
    question: text,
    question_id: text,
    tech_doc_url: text,
    source_revision: z.number().int().nonnegative().default(0),
    constitution_source: z.string().optional(),
    config_digest: z.string().optional(),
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

export type DemandOperation = "edit" | "redevelop" | "start" | "decision" | "resume" | "cancel";
export type DemandInput = MaterialChange | Record<
  string,
  string | string[] | z.infer<typeof draftPath>[] | AgentQuestionAnswerItem[] | {finding_id:string;action:string}[] | number | boolean | { pmo: string; branch: string; tech_doc_url?: string }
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
