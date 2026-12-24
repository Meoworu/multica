import { z } from "zod";
import { parseWithFallback } from "./schema";

const endpoint = "/api/local/resource-subscriptions";
const id = z.string().trim().min(1);
const revision = z.number().int().positive();
const text = z.string().catch("");
const strings = z.array(z.string());
const count = z.number().int().nonnegative().catch(0);
const counts = z.object({ skills: count, agents: count, squads: count, workflows: count });
const state = z.enum([
  "prepared", "duplicate", "unchanged", "applied", "runtime", "pending", "failed",
  "removed", "cancelled", "unknown",
]);

const operation = z.object({
  state: state.catch("unknown"),
  operation_id: id.optional(),
  subscription_id: id.optional(),
  revision: revision.optional(),
  candidate_id: id.optional(),
  branch: id.optional().catch(undefined),
  git_commit: z.string().optional(),
  manifest_sha256: z.string().optional(),
  runtimes: z.array(z.object({ id, name: text })).catch([]),
  changes: strings.default([]),
  code: text,
  path: text,
  reason: text,
  recovery: text,
});
export type ResourceOperation = z.infer<typeof operation>;

const resource = z.object({
  kind: z.enum(["skill", "agent", "squad", "workflow", "unknown"]).catch("unknown"),
  id,
  key: id,
  name: text,
  version: text,
  steps: z.array(z.object({ status_key: id })).optional().catch(undefined),
  files: strings.catch([]),
  bindings: strings.catch([]),
});

const subscription = z.object({
  id,
  revision,
  name: text,
  repository: text,
  branch: text,
  directory: text,
  version: text,
  counts: counts.catch(() => counts.parse({})),
  auto_update: z.boolean().catch(false),
  authorized: z.boolean().catch(false),
  checked_at: z.string().nullable().catch(null),
  check_result: state.or(z.enum(["installed", "checking", "idle", "resource_binding_invalid", "git_failed", "source_changed", "invalid_package", "digest_mismatch"])).catch("unknown"),
  git_commit: text,
  manifest_sha256: text,
  runtime_id: z.string().nullable().catch(null),
  workflow_roles: z.record(z.string(), z.array(z.object({ role: id, agent_id: id, name: text }))).catch({}),
  resources: z.array(resource).catch([]),
  pending: operation.nullable().catch(null),
});
export type ResourceSubscription = z.infer<typeof subscription>;

// Catch malformed payloads before the generic schema logger receives raw source metadata.
const card = subscription.nullable().catch(null);
const cards = z.array(card).catch([]);
export function parseResourceSubscriptions(data: unknown): ResourceSubscription[] {
  return parseWithFallback<z.infer<typeof cards>>(data, cards, [], { endpoint })
    .filter((entry) => entry !== null);
}

export function parseResourceSubscription(data: unknown): ResourceSubscription | null {
  return parseWithFallback<ResourceSubscription | null>(data, card, null, { endpoint });
}

export function parseResourceOperation(data: unknown): ResourceOperation {
  const unknown = operation.parse({});
  return parseWithFallback(data, operation.catch(unknown), unknown, { endpoint });
}

export function canConfirmResourceOperation(result: ResourceOperation): boolean {
  return result.state === "pending" && Boolean(result.operation_id && result.subscription_id &&
    result.candidate_id && result.revision && result.changes.length) &&
    /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/i.test(result.git_commit ?? "") &&
    /^[a-f0-9]{64}$/i.test(result.manifest_sha256 ?? "");
}
