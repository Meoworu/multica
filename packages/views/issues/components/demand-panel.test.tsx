import { expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { DemandPanel } from "./demand-panel";

const state = vi.hoisted(() => ({
  mutate: vi.fn(),
  access: vi.fn(async () => {}),
  fetching: false,
  demand: null as unknown,
  entry: "general",
}));

vi.mock("../../platform", () => ({ useLocalDaemonStatus: () => ({daemonId:"local"}) }));
vi.mock("@multica/core/projects", () => ({ projectResourcesOptions: () => ({
  data: [{id:"repo",resource_type:"local_directory",resource_ref:{daemon_id:"local"}}],
}) }));
vi.mock("@multica/core/issues", () => ({
  reportConfirmationAccess: state.access,
  demandOptions: () => ({data:state.demand, isFetching:state.fetching}),
  demandEntryOptions: () => ({data:{entry:state.entry,available:true}}),
  useChangeDemand: () => ({mutate:state.mutate}),
}));
vi.mock("@tanstack/react-query", () => ({useQuery: (options: unknown) => options}));

const panel = <DemandPanel wsId="w" projectId="p" issueId="i" squadId="s" userId="u" />;

it.each([["FD-4",""],["FD-4","a"]])("starts with required PMO and optional branch %s %s",(pmo,branch) => {
  state.demand=null;
  state.entry="general";
  renderWithI18n(panel);
  expect(screen.getAllByRole("textbox")).toHaveLength(3);
  fireEvent.change(screen.getByLabelText(/PMO/), {target:{value:pmo}});
  fireEvent.change(screen.getByLabelText(/Branch/), {target:{value:branch}});
  fireEvent.click(screen.getByRole("button"));
  expect(state.mutate).toHaveBeenLastCalledWith({
    op:"start",
    input:{entry:"general",squad_id:"s",resource_id:"repo",request_id:expect.any(String),
      ...(pmo && {pmo}),...(branch && {branch})},
  });
});

it.each(["general", "direct"])("requires a PMO for new %s tasks", entry => {
  state.demand=null;
  state.entry=entry;
  renderWithI18n(panel);
  expect(screen.getByRole("button",{hidden:true})).toBeDisabled();
});

it("starts general work with manually supplied requirements and no material source", () => {
  state.demand=null;
  state.entry="general";
  renderWithI18n(panel);
  fireEvent.change(screen.getByLabelText("PMO"), {target:{value:"FD-404"}});
  fireEvent.change(screen.getByLabelText("Requirement details"), {target:{value:"Add a date filter"}});
  fireEvent.click(screen.getByRole("button"));
  expect(state.mutate).toHaveBeenLastCalledWith({op:"start",input:{entry:"general",squad_id:"s",resource_id:"repo",pmo:"FD-404",requirement_text:"Add a date filter",request_id:expect.any(String)}});
  expect(screen.queryByText("Technical document URL (optional)")).toBeNull();
});

it("keeps product clarification available after materials handoff", () => {
  state.demand={id:"id",workflow_version:"direct",daemon_id:"local",actor_id:"u",
    status:"awaiting_user",phase:"product",revision:3,run_id:"run",
    state:{question_id:"product-question",question:"Which filter should be selected by default?",materials:{version:2,handed_off:true}}};
  renderWithI18n(panel);
  expect(screen.getByText("Which filter should be selected by default?")).toBeVisible();
  expect(screen.getByRole("textbox")).toBeVisible();
});

it("keeps direct PMO required",()=>{
  state.demand=null;
  state.entry="direct";
  renderWithI18n(panel);
  expect(screen.getByRole("button",{hidden:true})).toBeDisabled();
});

it("binds acceptance to the reviewed candidate and disables an outdated view",()=>{
  state.entry="direct";
  const run={
    id:"id",workflow_version:"general-v1",daemon_id:"local",actor_id:"u",
    status:"awaiting_user",phase:"self_test",round:2,revision:3,run_id:"run",
    state:{candidate_tree:"tree",general:{
      evidence:[{acceptance_id:"AC1",task_id:"T1",result:"ok",detail:"passed"}],
      history:[],report_digest:"report",verdict:"PASS",
    }},
  };
  state.demand=run;
  const {rerender}=renderWithI18n(panel);
  expect(screen.getByText("AC1 · T1 · ok")).toBeVisible();
  fireEvent.click(screen.getByRole("button",{name:"Self-test passed, accept"}));
  expect(state.mutate).toHaveBeenLastCalledWith({op:"decision",input:{
    choice:"accept",entry:"general",revision:3,demand_id:"id",run_id:"run",
    round:2,candidate_tree:"tree",report_digest:"report",request_id:expect.any(String),
  }});
  state.demand={...run,status:"verifying",phase:"confirm"};
  rerender(<DemandPanel {...panel.props} />);
  expect(screen.queryByRole("button",{name:"Self-test passed, accept"})).toBeNull();
});

it("explains a changed candidate and metric recovery without allowing acceptance",()=>{
  const run = {
    id:"id", workflow_version:"general-v1", daemon_id:"local", actor_id:"u",
    status:"waiting_metrics", phase:"review", round:1, revision:1, run_id:"run",
    state:{general:{evidence:[],history:[]}},
  };
  state.demand=run;
  const {rerender}=renderWithI18n(panel,{locale:"zh-Hans"});
  expect(screen.getByText(/正在汇总耗时统计/)).toBeVisible();
  state.demand={...run,status:"blocked",phase:"develop",blocked_reason:"candidate_changed",
    state:{general:{...run.state.general,timing_incomplete:true}}};
  rerender(<DemandPanel {...panel.props} />);
  expect(screen.getByText(/研发工程师将重新验证/)).toBeVisible();
  expect(screen.getByText("耗时统计不完整")).toBeVisible();
  expect(screen.queryByRole("button",{name:"自测通过，确认交付"})).toBeNull();
});

it("shows the initiator hint without exposing the question to a different user",()=>{
 state.demand={workflow_version:"direct",daemon_id:"local",actor_id:"other",status:"awaiting_user",phase:"planning",state:{question:"private text"}}
 renderWithI18n(panel)
 expect(screen.queryByText("private text")).toBeNull()
 expect(screen.getByText("Use the initiating account to answer.")).toBeVisible()
})

it("shows a pending receipt without offering a retry", () => {
  state.demand = { workflow_version: "direct", daemon_id: "local", actor_id: "u", status: "active",
    phase: "product", resource_id: "repo", active_task_id: "task", receipt_pending: true, state: { confirm_version: 1 } };
  renderWithI18n(panel);
  expect(screen.getByText(/Checking the agent’s result/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
});

it("reports only the device mismatch and hides the answer on another device", () => {
  state.demand = { workflow_version: "direct", daemon_id: "other", resource_id: "repo", actor_id: "u",
    phase: "product", status: "awaiting_user", state: { confirm_version: 1, question: "private question" } };
  renderWithI18n(panel);
  expect(screen.queryByText("private question")).toBeNull();
  expect(state.access).toHaveBeenCalledWith("w", "i", "device_mismatch", expect.any(String));
});

it("leaves a linked question in its comment only", () => {
  state.demand={id:"id",workflow_version:"direct",daemon_id:"local",actor_id:"u",
    status:"awaiting_user",phase:"product",revision:3,run_id:"run",
    state:{question_id:"linked",question:"Choose scope"}};
  renderWithI18n(<DemandPanel {...panel.props} inlineQuestions={["linked"]}/>);
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByText("Choose scope")).toBeNull();
});

it("keeps an unsupported interaction read-only",()=>{
  state.demand={workflow_version:"direct",actor_id:"u",status:"blocked",daemon_id:"local",phase:"binding",
    blocked_reason:"Update required",state:{upgrade_required:true}};
  renderWithI18n(panel);
  expect(screen.getByText("Update required")).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
});

it("binds explicit UI testing to the reviewed candidate without approving delivery",()=>{
  state.demand={id:"d",workflow_version:"direct",actor_id:"u",daemon_id:"local",phase:"review",
    status:"awaiting_user",revision:4,run_id:"run",state:{interaction:true,manual:{stage:"choice",round:1},candidate_tree:"tree",head:"head"}};
  renderWithI18n(panel);
  fireEvent.click(screen.getByText("Start UI test"));
  fireEvent.click(screen.getByTestId("agent-question-submit"));
  expect(state.mutate).toHaveBeenLastCalledWith(expect.objectContaining({op:"decision",
    input:expect.objectContaining({choice:"start_ui_test",head:"head",candidate_tree:"tree",revision:4,reply_id:expect.any(String)})}));
});

it("allows the current member to correct a prepared target", async () => {
  state.demand = { id:"a", revision:2, actor_id:"other", workflow_version:"direct", phase:"preparation", status:"ready",
    branch:"feature/a", pmo:"FD-42", state:{}, preparation:{actual_directory:"/repo",actual_branch:"feature/a"} };
  renderWithI18n(panel);
  fireEvent.click(screen.getByText("Edit development target", { selector:"summary" }));
  fireEvent.change(await screen.findByLabelText(/Branch/), {target:{value:"feature/b"}});
  fireEvent.click(screen.getByRole("button",{name:"Edit development target"}));
  expect(state.mutate).toHaveBeenLastCalledWith(expect.objectContaining({op:"edit",input:expect.objectContaining({
    revision:2, development:{pmo:"FD-42",branch:"feature/b",tech_doc_url:""},
  })}));
});

it("shows directory recovery and resumes the displayed request without an authorization key", () => {
  state.demand = { id:"a", revision:3, actor_id:"other", workflow_version:"direct", phase:"preparation",
    status:"blocked", blocked_reason:"resource_changed", branch:"feature/a", pmo:"FD-42", state:{}, preparation:{} };
  renderWithI18n(panel);
  expect(screen.getByRole("status")).toHaveTextContent(/project directory/);
  fireEvent.click(screen.getByRole("button", { name: /resume|continue/i }));
  expect(state.mutate).toHaveBeenLastCalledWith({
    op:"resume", input:{ request_id:expect.any(String), revision:3, demand_id:"a", run_id:undefined },
  });
});

it("keeps the PMO field focused during a background refresh", () => {
  state.demand = null;
  state.entry = "general";
  const { rerender } = renderWithI18n(panel);
  const input = screen.getByLabelText("PMO");
  input.focus();
  fireEvent.change(input, { target: { value: "FD-4" } });
  try {
    state.fetching = true;
    rerender(<DemandPanel {...panel.props} />);
    expect(input).toBeEnabled();
    expect(input).toHaveFocus();
    expect(input).toHaveValue("FD-4");
  } finally {
    state.fetching = false;
  }
});
