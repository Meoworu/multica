// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  canConfirmResourceOperation,
  parseResourceOperation,
  parseResourceSubscription,
  parseResourceSubscriptions,
} from "./resource-subscriptions";

const card = { id: "subscription", revision: 1, name: "Team", branch: "main" };
const pending = {
  state: "pending",
  operation_id: "check",
  subscription_id: card.id,
  revision: card.revision,
  candidate_id: "candidate",
  git_commit: "a".repeat(40),
  manifest_sha256: "b".repeat(64),
  changes: ["skills/example/SKILL.md"],
};

describe("resource subscription responses", () => {
  it("keeps usable cards when a sibling is malformed", () => {
    const cards = parseResourceSubscriptions([null, {}, { ...card, counts: { skills: 22, agents: "bad" } }]);
    expect(cards).toHaveLength(1);
    expect(cards[0]).toMatchObject({
      id: card.id,
      auto_update: false,
      counts: { skills: 22, agents: 0, squads: 0, workflows: 0 },
      checked_at: null,
      resources: [],
    });
    expect(parseResourceSubscriptions({})).toEqual([]);
  });

  it("retains safe failure codes and drops malformed role mappings", () => {
    const role = { agent_id: "a", name: "Local", role: "Reader" };
    expect(parseResourceSubscription({ ...card, check_result: "git_failed", workflow_roles: { flow: [role] } }))
      .toMatchObject({ check_result: "git_failed", workflow_roles: { flow: [role] } });
    expect(parseResourceSubscription({ ...card, workflow_roles: { flow: [null] } })?.workflow_roles).toEqual({});
  });

  it("retains the target branch separately from the current subscription", () => {
    const detail = parseResourceSubscription({ ...card, pending: { ...pending, branch: "release/test" } });
    expect(detail?.branch).toBe("main");
    expect(detail?.pending?.branch).toBe("release/test");
    expect(parseResourceOperation({ ...pending, branch: 42 }).branch).toBeUndefined();
  });

  it("rejects malformed identities and revisions", () => {
    for (const data of [null, {}, { ...card, id: "" }, { ...card, revision: 1.5 }]) {
      expect(parseResourceSubscription(data)).toBeNull();
    }
  });

  it("retains workflow metadata without enabling execution", () => {
    const workflow = { kind: "workflow", id: "workflow", key: "sample", name: "Flow", version: "1", bindings: ["agent"] };
    const detail = parseResourceSubscription({ ...card, resources: [{ ...workflow, executable: true }], pending });
    expect(detail?.resources).toEqual([{ ...workflow, files: [] }]);
    expect(detail?.pending?.candidate_id).toBe("candidate");
    expect(canConfirmResourceOperation(parseResourceOperation(pending))).toBe(true);
  });

  it("never confirms unknown states, partial decisions, or malformed changes", () => {
    for (const data of [
      null, [], {}, { ...pending, state: "future" }, { ...pending, state: "runtime" },
      { ...pending, candidate_id: null }, { ...pending, git_commit: "bad" },
      { ...pending, manifest_sha256: "" }, { ...pending, revision: undefined },
      { ...pending, changes: ["good", 42] },
    ]) {
      expect(canConfirmResourceOperation(parseResourceOperation(data))).toBe(false);
    }
    expect(parseResourceOperation({ state: "future" }).state).toBe("unknown");
    expect(parseResourceSubscription({ ...card, check_result: "future" })?.check_result).toBe("unknown");
  });

  it("accepts runtime choices before a subscription exists", () => {
    const runtime = { id: "rt", name: "Local runtime" };
    const result = parseResourceOperation({ ...pending, subscription_id: undefined, state: "runtime", runtimes: [runtime] });
    expect(result.runtimes).toEqual([runtime]);
    expect(result.operation_id).toBe("check");
  });
});
