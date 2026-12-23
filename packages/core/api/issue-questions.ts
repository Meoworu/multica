import { z } from "zod";
import { parseWithFallback } from "./schema";

const actions: Record<string, readonly string[]> = {
  agent: ["answer"],
  coordinator: ["answer"],
  binding: ["start"],
  blocked: ["resume", "return_product"],
  ui: ["login", "select", "ack", "manual", "accept", "retry", "repair"],
  manual: [
    "start_ui_test", "start_manual", "defer_self_test", "environment", "pause",
    "save_manual_draft", "submit_manual_batch", "repair", "retest", "retry_commit",
    "verify_commit", "accept_commit",
  ],
  demand: [
    "answer", "resolve_analysis", "feedback", "replace_tech_doc", "withdraw_tech_doc",
    "confirm_materials", "supplement_materials", "recheck_conflict", "retry_ui",
    "recheck_auth", "resend_auth", "recheck_ui",
  ],
};

const text = z.string().catch("");
const list = z.array(z.string()).catch([]);
const count = z.number().int().nonnegative().catch(0);
const reply = z.object({
  reply_id: text,
  actor_id: text,
  created_at: text,
  snapshot: z.object({
    choice: text,
    note: text,
    selected: list,
    paths: z.array(z.object({ path_id: text, choice: text, reason: text })).catch([]),
    answers: z.array(z.object({
      question_id: text, option_ids: list, other: text, supplement: text,
    })).catch([]),
  }),
});
const execution = z.object({
  target_agent: text,
  status: text,
  reason: text,
  step: text,
  attempt: z.number().int().positive(),
});
const card = z.object({
  id: z.string().min(1),
  version: count,
  subject_revision: count,
  attempt: count,
  question_id: text,
  run_id: text,
  authorization_id: text,
  comment_id: text,
  status: text,
  delivery: text,
  kind: text,
  successor_id: text,
  can_answer: z.boolean().catch(false),
  allowed_actions: list,
  retry_actions: list,
  snapshot: z.object({ question: text }).optional().catch(undefined),
  reply: reply.optional().catch(undefined),
  execution: execution.optional().catch(undefined),
}).transform((item) => {
  const allowed = Object.hasOwn(actions, item.kind) ? actions[item.kind] ?? [] : [];
  const supported = item.version === 1 && allowed.length > 0;
  return {
    ...item,
    can_answer: supported && item.can_answer && item.status === "open" &&
      item.delivery === "sent" && item.allowed_actions.length > 0 &&
      item.allowed_actions.every((action) => allowed.includes(action)),
    retry_actions: supported ? item.retry_actions.filter((step) =>
      step === "delivery" ? item.status === "open" && item.delivery === "pending" && item.attempt > 0 :
        step === "execution" && item.execution?.status === "failed") : [],
  };
});
const page = z.object({ items: z.array(card), actionable_count: count, before: text });
export type QuestionCard = z.infer<typeof card>;
export type QuestionFilter = {
  comment_ids?: string;
  question_id?: string;
  run_id?: string;
  ask_key?: string;
  before?: string;
};
export type QuestionRetry = { step: "delivery" | "execution"; request_id: string; attempt: number };

export function parseQuestions(raw: unknown) {
  return parseWithFallback<z.infer<typeof page>>(raw, page, { items: [], actionable_count: 0, before: "" }, {
    endpoint: "issues/questions",
  });
}

// A slow poll from another window must not reopen an answered managed card
// or restore a retry button for an earlier attempt.
export function reconcileQuestionPage(previous: unknown, incoming: unknown) {
  const oldPage = page.safeParse(previous);
  const nextPage = page.safeParse(incoming);
  if (!oldPage.success || !nextPage.success) return incoming;
  const existing = new Map(oldPage.data.items.map((item) => [item.id, item]));
  const items = nextPage.data.items.map((item) => {
    const prior = existing.get(item.id);
    if (!prior || item.kind === "agent" || prior.version !== item.version) return item;
    if (prior.status !== "open" && item.status === "open" && prior.reply && item.can_answer) return prior;
    if (item.execution && prior.execution && item.execution.attempt < prior.execution.attempt) return prior;
    if (prior.execution?.status === "unverified" &&
        item.execution?.attempt === prior.execution.attempt &&
        ["waiting", "queued", "running"].includes(item.execution.status)) return prior;
    return item;
  });
  return { ...nextPage.data, items };
}
