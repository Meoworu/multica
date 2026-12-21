import { expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { DemandPanel } from "./demand-panel";

const state = vi.hoisted(() => ({
  mutate: vi.fn(),
  demand: null as unknown,
  entry: "general",
}));

vi.mock("../../platform", () => ({ useLocalDaemonStatus: () => ({daemonId:"local"}) }));
vi.mock("@multica/core/projects", () => ({ projectResourcesOptions: () => ({
  data: [{id:"repo",resource_type:"local_directory",resource_ref:{daemon_id:"local"}}],
}) }));
vi.mock("@multica/core/issues", () => ({
  demandOptions: () => ({data:state.demand}),
  demandEntryOptions: () => ({data:{entry:state.entry,available:true}}),
  useChangeDemand: () => ({mutate:state.mutate}),
}));
vi.mock("@tanstack/react-query", () => ({useQuery: (options: unknown) => options}));

const panel = <DemandPanel wsId="w" projectId="p" issueId="i" squadId="s" userId="u" />;

it.each([["",""],["FD-4",""],["","a"],["FD-4","a"]])("starts with optional inputs %s %s",(pmo,branch) => {
  state.demand=null;
  state.entry="general";
  renderWithI18n(panel);
  expect(screen.getAllByRole("textbox")).toHaveLength(2);
  fireEvent.change(screen.getByLabelText(/PMO/), {target:{value:pmo}});
  fireEvent.change(screen.getByLabelText(/Branch/), {target:{value:branch}});
  fireEvent.click(screen.getByRole("button"));
  expect(state.mutate).toHaveBeenLastCalledWith({
    op:"start",
    input:{entry:"general",squad_id:"s",resource_id:"repo",request_id:expect.any(String),
      ...(pmo && {pmo}),...(branch && {branch})},
  });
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
