import { expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { initialQuestionTarget, demandQuestionTarget, DemandQuestion, DemandSource } from "./demand-question";

it("keeps one reply id for a retry and clears the response on a different question", () => {
  const submit = vi.fn();
  const view = (id: string) => <DemandQuestion questionId={id} question="UI?" submit={submit} />;
  const { rerender } = renderWithI18n(view("first"));
  const answer = screen.getByRole("textbox");
  fireEvent.change(answer, { target: { value: "无 UI 稿" } });
  fireEvent.click(screen.getByRole("button"));
  fireEvent.click(screen.getByRole("button"));
  expect(submit.mock.calls[0]?.[0]).toMatchObject({ choice: "answer", question_id: "first", note: "无 UI 稿", reply_id: expect.any(String) });
  expect(submit.mock.calls[1]).toEqual(submit.mock.calls[0]);
  rerender(view("second"));
  expect(screen.getByRole("textbox")).toHaveValue("");
  expect(screen.getByRole("button")).toBeDisabled();
});

it("separates an empty edit from an explicit withdrawal", () => {
  const submit = vi.fn();
  renderWithI18n(<DemandSource current="https://demo.feishu.cn/docx/a" questionId="q" pmo="FD-1" branch="FD-1" submit={submit} />);
  fireEvent.click(screen.getByText(/Technical document URL/));
  const replace = screen.getByRole("button", { name: "Replace document" });
  expect(replace).toBeDisabled();
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "https://demo.feishu.cn/docx/b" } });
  fireEvent.click(replace);
  expect(submit.mock.calls[0]?.[0]).toMatchObject({ choice: "replace_tech_doc", question_id: "q",
    development: { pmo: "FD-1", branch: "FD-1", tech_doc_url: "https://demo.feishu.cn/docx/b" } });
  fireEvent.click(screen.getByRole("button", { name: "Remove document and use PRD" }));
  expect(submit.mock.calls[1]?.[0]).toMatchObject({ choice: "withdraw_tech_doc", question_id: "q" });
});

it("links only trusted document and selection URLs, excluding punctuation", () => {
  const doc = "https://demo.feishu.cn/docx/abc";
  const ui = "https://zhuque.corp.qunar.com/jarvis/control/figma/check?figmaKey=abc&pmo=FD-1";
  const question = `PRD（${doc}）请打开 ${ui}，https://demo.feishu.cn.example.org/test`;
  renderWithI18n(<DemandQuestion questionId="q" question={question} submit={vi.fn()} />);
  expect(screen.getAllByRole("link").map(link => link.getAttribute("href"))).toEqual([doc, ui]);
});

it("offers a copy action when the local shell denies external navigation", () => {
  vi.stubGlobal("desktopAPI", {});
  try {
    const url = "https://demo.feishu.cn/docx/abc";
    renderWithI18n(<DemandQuestion questionId="q" question={url} submit={vi.fn()} />);
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.getByRole("button", { name: /Copy link/i })).toHaveTextContent(url);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("submits only one decision with the analysis version",()=>{
 const submit=vi.fn()
 const findings=["HIGH","LOW"].map((level,i)=>({id:"A"+i,level,location:"spec.md",impact:"missing step",suggestion:"clarify"}))
 renderWithI18n(<DemandQuestion questionId="q" question="Choose" submit={submit} state={{confirmation:{analysis:{findings,artifact_digest:"abc",findings_digest:"def"}}}}/>)
 fireEvent.click(screen.getAllByRole("button",{name:"Approve fix"})[0]!)
 fireEvent.click(screen.getAllByRole("button",{name:"Approve fix"})[0]!)
 expect(submit.mock.calls[0]).toEqual(submit.mock.calls[1])
 expect(submit).toHaveBeenCalledWith(expect.objectContaining({choice:"resolve_analysis",artifact_digest:"abc",findings_digest:"def",decisions:[{finding_id:"A0",action:"fix"}]}))
})

it.each([false,true])("keeps a fix available when a required check fails (partial=%s)", partial => {
 const findings=["HIGH","LOW"].map(level=>({id:level,level,location:"spec.md",impact:"risk",suggestion:"fix"}))
 const analysis={findings,artifact_digest:"abc",findings_digest:"def",gate_passed:false,gate_reason:"Missing coverage"}
 renderWithI18n(<DemandQuestion questionId="q" question="Choose" submit={vi.fn()} state={{confirmation:{analysis},decisions:partial?{HIGH:"ignore"}:{}}}/>)
 expect(screen.getByRole("alert")).toHaveTextContent("Missing coverage")
 expect(screen.getByRole("button",{name:partial?"Ignore finding":"Ignore all remaining"})).toBeDisabled()
 expect(screen.getAllByRole("button",{name:"Approve fix"})[0]).toBeEnabled()
})

it("binds managed answers to the rendered option digest and retries the same reply", () => {
  const submit=vi.fn()
  renderWithI18n(<DemandQuestion questionId="q" question="Choose" submit={submit} state={{confirmation:{question_digest:"digest",questions:[{id:"scope",title:"Scope?",type:"single",allow_other:false,options:[{id:"a",label:"First"},{id:"b",label:"Second"}]}]}}}/>)
  fireEvent.click(screen.getByText("First"))
  const button=screen.getByTestId("agent-question-submit")
  fireEvent.click(button)
  fireEvent.click(button)
  expect(submit.mock.calls[0]?.[0]).toMatchObject({choice:"answer",question_digest:"digest",answers:[{question_id:"scope",option_ids:["a"]}]})
  expect(submit.mock.calls[0]).toEqual(submit.mock.calls[1])
})

it.each([["awaiting_user","choice"],["verifying","path"],["awaiting_user","report"],["verifying","environment"],["verifying","paused"],["deferred","deferred"]])("identifies acceptance %s/%s without a generic question", (status,stage)=>{
 expect(demandQuestionTarget(status,"","run", {stage,round:3})).toBe("demand-question-manual-run-3-"+stage);
 expect(demandQuestionTarget("delivering","","run",{stage,round:3})).toBeUndefined();
});

it("never transfers an answer to changed options after a reconnect",()=>{
 const submit=vi.fn()
 const card=(digest:string)=><DemandQuestion questionId="same" question="Choose" submit={submit} state={{confirmation:{question_digest:digest,questions:[{id:"scope",title:"Scope?",type:"single",allow_other:false,options:[{id:"a",label:digest},{id:"b",label:"Second"}]}]}}}/>
 const {rerender}=renderWithI18n(card("First"))
 fireEvent.click(screen.getByText("First"))
 rerender(card("Changed"))
 expect(screen.getByRole("radio",{name:/Changed/})).not.toBeChecked()
 expect(submit).not.toHaveBeenCalled()
})

it.each(["comment-1","demand-question-product","demand-question-planning","demand-question-manual-run-3-path"])("preserves deep links when opening %s",target=>{
 expect(initialQuestionTarget([target],"")).toBe(target)
 expect(initialQuestionTarget([target],"demand-question-old")).toBeUndefined()
 expect(initialQuestionTarget([target],"deliverable-1")).toBeUndefined()
 expect(initialQuestionTarget(["comment-2",target],target)).toBe(target)
})
