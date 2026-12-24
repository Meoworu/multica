// @vitest-environment node
import { expect, it } from "vitest";
import { parseDemand, parseDemandEntry, parseConfirmationHistory } from "./demand";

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

it("keeps the source without reading questions from demand state", () => {
  const state = { tech_doc_url: "https://demo.feishu.cn/docx/a", source_revision: 3 };
  const parsed = parseDemand({ ...raw, state: { ...state, question: "UI?", question_id: id, materials: { question: {} } } }, id, id)?.state;
  expect(parsed).toMatchObject(state);
  expect(parsed).not.toHaveProperty("question");
  expect(parsed).not.toHaveProperty("question_id");
  expect(parsed).not.toHaveProperty("materials");
  expect(() => parseDemand({ ...raw, state: { ...state, source_revision: -1 } }, id, id)).toThrow();
});

it("validates squad entry and keeps general runs distinct", () => {
  const entry = { squad_id: id, entry: "general", available: true };
  expect(parseDemandEntry(entry,id)).toMatchObject(entry);
  expect(() => parseDemandEntry(entry,"other")).toThrow();
  expect(() => parseDemandEntry({...entry,entry:"unknown"},id)).toThrow();
  expect(() => parseDemandEntry({...entry,available:"yes"},id)).toThrow();
  const general = { verdict: "PASS", history: [{phase:"review",summary:"OK"}] };
  const item = parseDemand({...raw, workflow_version:"general-v1", state:{general}},id,id);
  expect(item?.state.general).toMatchObject(general);
  expect(item?.workflow_version).toBe("general-v1");
  expect(() => parseDemand({...raw,state:{general:{history:42}}},id,id)).toThrow();
});

it("keeps permission hints and strips non-diagnostic fields from history", () => {
  const denied = parseDemand({ ...raw, state: {}, can_answer: false, access_reason: "initiator_only" }, id, id);
  expect(denied?.can_answer).toBe(false);
  expect(denied?.access_reason).toBe("initiator_only");
  const history = parseConfirmationHistory([{
    seq: 1, at: "2026-12-22T00:00:00Z", question: "private",
    detail: { event: "daemon", epoch: 1, attempt: 1, result: "completed", note: "private", path: "/private" },
  }]);
  expect(history).toHaveLength(1);
  expect(JSON.stringify(history)).not.toContain("private");
});

it("reads preparation independently of a running agent", () => {
  const preparation = {actual_directory:"/repo",actual_branch:"feature/a",head:sha,reason:""};
  expect(parseDemand({...raw,status:"ready",preparation},id,id)?.preparation).toEqual(preparation);
  expect(parseDemand({...raw,preparation:42},id,id)?.preparation).toBeNull();
});
