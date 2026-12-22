// @vitest-environment node
import { expect, it } from "vitest";
import { parseDemand } from "../api/demand";

const id = "0541e714-e4ef-4e84-b583-708b194677cb";
const response = { id, issue_id: id, workspace_id: id, revision: 1, round: 1, state: {} };
const input = { task_id: id, run_id: id, pmo: "FD-7", squad_kind: "frontend", requirement_text: "Add a search filter", sources: [], source_revision: 1 };
const materials = { version: 2, input, handed_off: false };

it("does not infer approval from legacy, missing or unknown material state", () => {
  expect(parseDemand(response, id, id)?.state.materials).toBeUndefined();
  for (const state of [{}, { ...materials, version: 99 }, { ...materials, approval: { decision: "confirmed" } }]) {
    expect(parseDemand({ ...response, state: { materials: state } }, id, id)?.state.materials).toBeUndefined();
  }
  expect(parseDemand({ ...response, state: { materials } }, id, id)?.state.materials?.approval).toBeUndefined();
});

it("keeps source identity and review revision without treating waits as approval", () => {
  const question = { kind: "materials-review", question_id: id, task_id: id, run_id: id, source_revision: 3, basis_digest: "b".repeat(64), available_actions: ["confirm_materials", "supplement_materials"], display: "Review" };
  const state = { ...materials, input: { ...input, source_revision: 3, sources: [{ id: "ui", type: "ui", url: "https://example.test/design", source_pmo: "FD-9", figma_key: "fixture" }] }, question };
  expect(parseDemand({ ...response, state: { materials: state } }, id, id)?.state.materials).toMatchObject(state);
  expect(parseDemand({ ...response, state: { materials: state } }, id, id)?.state.materials?.approval).toBeUndefined();
});

it("ignores unknown questions and decisions without enabling actions", () => {
  const state = { ...materials, question: { kind: "future-kind", available_actions: ["confirm_materials"] } };
  expect(parseDemand({ ...response, state: { materials: state } }, id, id)?.state.materials).toBeUndefined();
});
