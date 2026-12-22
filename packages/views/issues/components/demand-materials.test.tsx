import { expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { DemandMaterials } from "./demand-materials";
import type { MaterialState } from "@multica/core/issues";

const state: MaterialState = {
  version: 2, handed_off: false,
  input: { task_id: "issue", run_id: "run", pmo: "FD-7", squad_kind: "frontend", source_revision: 2, requirement_text: "Add filter", sources: [] },
  basis: { version: 2, task_id: "issue", run_id: "run", pmo: "FD-7", source_revision: 2, revision: "a".repeat(64), basis_digest: "a".repeat(64), has_basis: true, requirement_text: "Add filter", materials: [], missing: [] },
  question: { kind: "materials-review", task_id: "issue", run_id: "run", source_revision: 2, question_id: "q", basis_digest: "a".repeat(64), available_actions: ["confirm_materials", "supplement_materials", "recheck_ui"], display: "PRD acquired; UI not saved. Open the design and save." },
};

it("submits explicit approval with the displayed revision and a stable retry id", () => {
  const submit = vi.fn();
  renderWithI18n(<DemandMaterials state={state} submit={submit} />);
  expect(screen.getByText(/PRD acquired; UI not saved/)).toBeVisible();
  const confirm = screen.getByRole("button", { name: "Confirm and continue" });
  fireEvent.click(confirm); fireEvent.click(confirm);
  expect(submit.mock.calls[0]?.[0]).toMatchObject({ choice: "confirm_materials", question_id: "q", expected_source_revision: 2, basis_digest: "a".repeat(64), reply_id: expect.any(String) });
  expect(submit.mock.calls[1]).toEqual(submit.mock.calls[0]);
  fireEvent.click(screen.getByRole("button", { name: "Saved, check again" }));
  expect(submit.mock.calls[2]?.[0]).toMatchObject({ choice: "recheck_ui" });
  expect(submit.mock.calls[2]?.[0]).not.toHaveProperty("basis_digest");
});

it("cannot approve empty basis and accepts direct requirement text", () => {
  const submit = vi.fn();
  renderWithI18n(<DemandMaterials state={{ ...state, basis: undefined, question: { ...state.question!, kind: "materials-input", available_actions: ["supplement_materials"] } }} submit={submit} />);
  expect(screen.queryByRole("button", { name: "Confirm and continue" })).toBeNull();
  fireEvent.change(screen.getByRole("textbox", { name: "Requirement details" }), { target: { value: "Add a date filter" } });
  fireEvent.click(screen.getByRole("button", { name: "Add materials or requirements" }));
  expect(submit.mock.calls[0]?.[0]).toMatchObject({ choice: "supplement_materials", requirement_text: "Add a date filter", expected_source_revision: 2 });
});

it.each([
  ["tech-doc", "Technical document URL (optional)"],
  ["prd", "PRD"],
  ["ui", "UI"],
])("submits a typed %s source without replacing omitted text", (type, label) => {
  const submit = vi.fn();
  renderWithI18n(<DemandMaterials state={state} submit={submit} />);
  fireEvent.click(screen.getByRole("radio", { name: label }));
  fireEvent.change(screen.getByRole("textbox", { name: "Material URL" }), { target: { value: "https://example.feishu.cn/docx/source" } });
  fireEvent.click(screen.getByRole("button", { name: "Add materials or requirements" }));
  expect(submit.mock.calls[0]?.[0]).toMatchObject({ choice: "supplement_materials", sources: [{ type, url: "https://example.feishu.cn/docx/source" }], expected_source_revision: 2 });
  expect(submit.mock.calls[0]?.[0]).not.toHaveProperty("requirement_text");
});

it("uses explicit source ids for removal and replacement", () => {
  const submit = vi.fn();
  renderWithI18n(<DemandMaterials state={{ ...state, input: { ...state.input, sources: [{ id: "original", type: "prd", url: "https://example.feishu.cn/docx/old" }] } }} submit={submit} />);
  fireEvent.click(screen.getByRole("button", { name: "Remove source" }));
  expect(submit.mock.calls[0]?.[0]).toMatchObject({ source_operation: "remove", source_ids: ["original"] });
  fireEvent.click(screen.getByRole("button", { name: "Replace source" }));
  fireEvent.change(screen.getByRole("textbox", { name: "Material URL" }), { target: { value: "https://example.feishu.cn/docx/new" } });
  fireEvent.click(screen.getAllByRole("button", { name: "Replace source" })[1]!);
  expect(submit.mock.calls[1]?.[0]).toMatchObject({ source_operation: "replace", source_ids: ["original"], sources: [{ type: "prd", url: "https://example.feishu.cn/docx/new" }] });
});

it("keeps account entry available alongside review without approving materials", () => {
  const submit = vi.fn();
  renderWithI18n(<DemandMaterials state={{ ...state, wait: { reason: "feishu-account", message: "Enter account", actions: ["answer"], task_id: "issue", question_id: "q", revision: 2 }, question: { ...state.question!, available_actions: [...state.question!.available_actions, "answer"] } }} submit={submit} />);
  fireEvent.change(screen.getByRole("textbox", { name: "Feishu username" }), { target: { value: "fixture" } });
  fireEvent.click(screen.getByRole("button", { name: "Submit answer and resume" }));
  expect(submit.mock.calls[0]?.[0]).toMatchObject({ choice: "answer", note: "fixture" });
  expect(submit.mock.calls[0]?.[0]).not.toHaveProperty("basis_digest");
});

it("separates explicit authorization resend from a read-only recheck", () => {
  const submit = vi.fn();
  renderWithI18n(<DemandMaterials state={{ ...state, question: { ...state.question!, available_actions: ["resend_auth", "recheck_auth"] } }} submit={submit} />);
  const resend = screen.getByRole("button", { name: "Request authorization again" });
  fireEvent.click(resend); fireEvent.click(resend);
  expect(submit.mock.calls[0]?.[0]).toMatchObject({ choice: "resend_auth", question_id: "q", expected_source_revision: 2, reply_id: expect.any(String) });
  expect(submit.mock.calls[1]).toEqual(submit.mock.calls[0]);
  fireEvent.click(screen.getByRole("button", { name: "Authorized, check again" }));
  expect(submit.mock.calls[2]?.[0]).toMatchObject({ choice: "recheck_auth" });
  expect(submit.mock.calls[2]?.[0]).not.toHaveProperty("basis_digest");
});

it("keeps uncertain UI as a draft until explicit approval",()=>{
 const submit=vi.fn()
 renderWithI18n(<DemandMaterials state={{...state,input:{...state.input,interaction:true}}} submit={submit}/>)
 expect(screen.queryByText(state.question!.display)).toBeNull()
 fireEvent.click(screen.getByLabelText("Not sure yet"))
 expect(submit).not.toHaveBeenCalled()
 fireEvent.click(screen.getByText("Confirm and continue"))
 expect(submit.mock.calls[0]?.[0]).toMatchObject({ui_disposition:"unknown"})
})

it.each(["ready", "partial", "lookup-error", "empty"])("limits %s to known sources and authorized actions", (mode) => {
  const submit = vi.fn();
  const prd = { type: "prd", source_id: "doc", source: "https://example.feishu.cn/docx/p", status: "ready" };
  const ui = { ...prd, type: "ui", source_id: "design", source: "FD-7" };
  const tech = mode === "partial";
  const zero = mode === "empty";
  const actions = zero ? ["supplement_materials"] : mode === "lookup-error" ? ["retry_ui"] : ["confirm_materials"];
  renderWithI18n(<DemandMaterials submit={submit} state={{
    ...state, input: {...state.input, interaction:true, sources:tech ? [{id:"doc",type:"tech-doc",url:prd.source}] : []},
    basis: {...state.basis!, has_basis:!zero, requirement_text:"", materials:zero ? [] : mode==="ready" ? [prd,ui] : [prd],
      missing: mode==="ready" ? [] : [{...ui,status:"missing",acquisition_state:mode}]},
    question: {...state.question!,available_actions:actions}
  }}/>);
  expect(screen.getAllByText(/^(PRD|UI|Technical document URL .*?) · /)).toHaveLength(tech?3:2);
  expect(screen.queryByText(state.question!.display)).toBeNull();
  if (mode==="lookup-error"){
    fireEvent.click(screen.getByRole("button",{name:"Check design again"}));
    expect(submit.mock.calls[0]?.[0]).toMatchObject({choice:"retry_ui",expected_source_revision:2});
    expect(submit.mock.calls[0]?.[0]).not.toHaveProperty("ui_disposition");
  }
  if(zero) expect(screen.queryByText("Confirm and continue")).toBeNull();
});
