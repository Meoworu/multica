import { z } from "zod";

const resultSchema = z.object({
  material_wait: z.object({
    reason: z.enum(["materials-review", "materials-input", "materials-conflict", "feishu-account", "feishu-auth", "feishu-permission", "ui-save"]),
    question_id: z.string().min(1),
    revision: z.number().int().positive(),
  }),
});

export function materialWaitReason(task: { id: string; status: string; result?: unknown }): string | undefined {
  if (task.status !== "completed") return undefined;
  const parsed = resultSchema.safeParse(task.result);
  if (!parsed.success || parsed.data.material_wait.question_id !== task.id) return undefined;
  return parsed.data.material_wait.reason;
}
