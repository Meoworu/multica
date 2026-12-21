// @vitest-environment node
import { expect, it } from "vitest";
import { parseDemand } from "./demand";

const id = "0541e714-e4ef-4e84-b583-708b194677cb";
const sha = "b".repeat(40);
const raw = {
  id, issue_id: id, workspace_id: id, run_id: id, phase: "confirm", status: "awaiting_user",
  revision: 3, round: 1, branch: "FD-42",
  state: { head: sha, candidate_tree: sha, diff: "patch" },
};

it("keeps local candidates and empty acceptance receipts distinct", () => {
  expect(parseDemand(raw,id,id)?.state.diff).toBe("patch");
  const done = parseDemand({...raw, status:"released", state:{acceptance_result:"passed"}},id,id);
  expect(done?.state.commit).toBe("");
  expect(done?.state.acceptance_result).toBe("passed");
});

it("refuses misrouted responses", () => {
  expect(() => parseDemand(raw, "other", id)).toThrow();
  expect(() => parseDemand({}, id, id)).toThrow();
  expect(parseDemand(null, id, id)).toBeNull();
});

it("preserves an active question and its explicitly bound source", () => {
  const state = { question: "UI?", question_id: id, tech_doc_url: "https://demo.feishu.cn/docx/a", source_revision: 3 };
  expect(parseDemand({ ...raw, state }, id, id)?.state).toMatchObject(state);
  expect(() => parseDemand({ ...raw, state: { ...state, source_revision: -1 } }, id, id)).toThrow();
});
