// @vitest-environment node
import { expect, it } from "vitest";
import { canChangeDemand, canPublishDemand, parseDemand, parseDemandArchive } from "./demand";

const id = "0541e714-e4ef-4e84-b583-708b194677cb";
const hash = "a".repeat(64);
const sha = "b".repeat(40);
const raw = {
  id, issue_id: id, workspace_id: id, run_id: id, phase: "confirm", status: "awaiting_user",
  revision: 3, round: 1, preview: false, branch: "FD-42", remote: "origin",
  state: { head: sha, candidate_tree: sha, report_digest: hash, final_digest: hash,
    publish_scope: hash, history: [{ sha, author: "A", title: "prior" }],
    acceptance_result: "passed", acceptance: "manual" },
};

it("binds a confirmation to verified history", () => {
  const d = parseDemand(raw, id, id)!;
  expect(canPublishDemand(d, false)).toBe(false);
  expect(canPublishDemand(d, true)).toBe(true);
  for (const history of [null, undefined, [{}]]) {
    const invalid = parseDemand({ ...raw, state: { ...raw.state, history } }, id, id)!;
    expect(canPublishDemand(invalid, true)).toBe(false);
  }
  expect(canPublishDemand({ ...d, preview: true }, true)).toBe(false);
});

it("keeps unfamiliar phases read-only and refuses misrouted responses", () => {
  const d = parseDemand({ ...raw, phase: "future" }, id, id)!;
  expect(canChangeDemand(d)).toBe(false);
  expect(canPublishDemand(d, true)).toBe(false);
  expect(() => parseDemand(raw, "other", id)).toThrow();
  expect(() => parseDemand({}, id, id)).toThrow();
  expect(parseDemand(null, id, id)).toBeNull();
  expect(parseDemandArchive([{ attachment_id: "bad" }])).toEqual([]);
});
