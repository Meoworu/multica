import { z } from "zod";

const identity = {
  task_id: z.string().min(1),
  run_id: z.string(),
  source_revision: z.number().int().nonnegative(),
};
const digest = z.string().regex(/^[a-f0-9]{64}$/);

export const materialSourceSchema = z.object({
  id: z.string().min(1),
  type: z.enum(["tech-doc", "prd", "ui"]),
  url: z.string().url(),
  source_pmo: z.string().optional(),
  figma_key: z.string().optional(),
});

const itemSchema = z.object({
  source_id: z.string(), acquisition_state:z.string().optional(),
  type: z.string(),
  source: z.string(),
  status: z.string(),
  path: z.string().optional(),
  sha256: digest.optional(),
  reason: z.string().optional(),
});

export const materialStateSchema = z.object({
  version: z.literal(2),
  input: z.object({interaction:z.boolean().optional(),
    ...identity,
    pmo: z.string().min(1),
    squad_kind: z.enum(["frontend", "general"]),
    requirement_text: z.string(),
    sources: z.array(materialSourceSchema),
  }),
  basis: z.object({
    ...identity,
    version: z.literal(2),
    pmo: z.string().min(1),
    revision: z.string().min(1),
    materials: z.array(itemSchema),
    missing: z.array(itemSchema),
    requirement_text: z.string(),
    basis_digest: digest,
    has_basis: z.boolean(),
  }).optional(),
  question: z.object({
    ...identity,
    kind: z.enum(["materials-review", "materials-input", "materials-conflict", "feishu-account", "feishu-auth", "feishu-permission", "ui-save"]),
    question_id: z.string().min(1),
    basis_digest: digest.optional(),
    available_actions: z.array(z.string()),
    display: z.string(),
  }).optional(),
  approval: z.object({
    ...identity,
    decision_id: z.string().min(1),
    question_id: z.string().min(1),
    actor_id: z.string().min(1),
    confirmed_at: z.string().min(1),
    basis_digest: digest,
    decision: z.literal("confirmed"),
  }).optional(),
  wait: z.object({
    reason: z.string(), message: z.string(), actions: z.array(z.string()),
    task_id: z.string(), question_id: z.string(), revision: z.number().int().nonnegative(),
  }).optional(),
  recovery: z.object({
    operation_id: z.string(), task_id: z.string(), source_path: z.string(),
    safety_check: z.string(), stage: z.string(),
  }).optional(),
  handed_off: z.boolean().default(false),
});

export type MaterialSource = z.infer<typeof materialSourceSchema>;
export type MaterialState = z.infer<typeof materialStateSchema>;
export type MaterialChange = {
  ui_disposition?:"none"|"unknown";
 choice: "retry_ui"|"confirm_materials" | "supplement_materials" | "recheck_auth" | "resend_auth" | "recheck_ui" | "recheck_conflict";
  question_id: string;
  reply_id: string;
  expected_source_revision: number;
  basis_digest?: string;
  requirement_text?: string;
  text_operation?: "append" | "replace" | "remove";
  sources?: MaterialSource[];
  source_operation?: "append" | "replace" | "remove";
  source_ids?: string[];
};
