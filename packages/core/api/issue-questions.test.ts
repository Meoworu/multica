// @vitest-environment node
import { expect, it } from "vitest";
import { parseQuestions, reconcileQuestionPage } from "./issue-questions";

it("keeps unknown actions, versions and missing permissions read-only", () => {
  const card = { id:"id", version:1, kind:"demand", status:"open", delivery:"sent", allowed_actions:["answer"], can_answer:true };
  const page = parseQuestions({items:[card,{...card,version:2},{...card,allowed_actions:["future"]},{...card,can_answer:null}]});
  expect(page.items.map(item=>item.can_answer)).toEqual([true,false,false,false]);
  expect(parseQuestions({items:null}).items).toEqual([]);
});

it("rejects cross-stage actions and ignores stale replies after a retry", () => {
  const card = {
    id: "test", kind: "ui", version: 1, status: "open", delivery: "sent",
    can_answer: true, allowed_actions: ["select"],
  };
  const open = parseQuestions({ items: [card] });
  expect(open.items[0]?.can_answer).toBe(true);
  for (const kind of ["coordinator", "manual", "toString"]) {
    expect(parseQuestions({ items: [{ ...card, kind }] }).items[0]?.can_answer).toBe(false);
  }
  const accepted = parseQuestions({ items: [{
    ...card, status: "answered", reply: { reply_id: "r", snapshot: { selected: ["1"] } },
    execution: { status: "queued", attempt: 2 },
  }] });
  expect(reconcileQuestionPage(accepted, open)).toEqual(accepted);
  const failed = parseQuestions({ items: [{
    ...accepted.items[0], execution: { status: "failed", attempt: 1 }, retry_actions: ["execution"],
  }] });
  expect(reconcileQuestionPage(accepted, failed)).toEqual(accepted);
});

it("keeps a missing receipt unverified across stale polls without enabling retry", () => {
  const page = (status: string, attempt = 1) => parseQuestions({ items: [{
    id: "question", version: 1, kind: "ui", status: "answered",
    execution: { status, attempt }, retry_actions: ["execution"],
  }] });
  const unverified = page("unverified");
  expect(unverified.items[0]?.retry_actions).toEqual([]);
  for (const status of ["waiting", "queued", "running"]) {
    expect(reconcileQuestionPage(unverified, page(status))).toEqual(unverified);
  }
  expect(reconcileQuestionPage(unverified, page("completed"))).toEqual(page("completed"));
  expect(reconcileQuestionPage(unverified, page("running", 2))).toEqual(page("running", 2));
});
