import { fireEvent, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { QuestionCard } from "@multica/core/issues";
import { renderWithI18n } from "../../test/i18n";
import { QuestionContext } from "./question-context";
import { CommentQuestion } from "./question-execution";

const poll = vi.hoisted(() => ({ fetching: false }));
const mutate = vi.fn();
const retry = vi.fn();
vi.mock("../../platform", () => ({ useLocalDaemonStatus: () => ({ daemonId: "local" }) }));
vi.mock("@multica/core/workspace/hooks", () => ({ useActorName: () => ({ getActorName: () => "Agent" }) }));
vi.mock("@tanstack/react-query", () => ({ useQuery: (options: unknown) => options }));
vi.mock("@multica/core/issues", () => ({
  demandOptions: () => ({ isFetching: poll.fetching, data: {
    status: "awaiting_user",
    id: "d", actor_id: "u", run_id: "r", revision: 4, phase: "planning", branch: "feature",
    blocked_reason: "platform_configuration_changed", state: { question_id: "q", question: "Details", actual_directory: "/project" },
  } }),
  useCardDecision: () => ({ mutate }),
  useRetryQuestion: () => ({ mutate: retry }),
}));

const card = {
  id: "q", question_id: "q", version: 1, kind: "blocked", subject_revision: 4,
  comment_id: "c", run_id: "r", status: "open", delivery: "sent",
  attempt: 0, authorization_id: "", successor_id: "", retry_actions: [],
  allowed_actions: ["resume"], can_answer: true,
};
const jump = vi.fn();
function view(items: QuestionCard[]) {
  return <QuestionContext.Provider value={{
    issue: "i", ws: "w", user: "u", jump, items,
  }}>
    <CommentQuestion id="c">Mention and link</CommentQuestion>
  </QuestionContext.Provider>;
}

it("replaces only a loaded card's notice and resumes the current run", () => {
  const { rerender } = renderWithI18n(view([]));
  expect(screen.getByText("Mention and link")).toBeVisible();
  rerender(view([card]));
  expect(screen.queryByText("Mention and link")).toBeNull();
  expect(screen.getByText(/constitution.md/)).toBeVisible();
  fireEvent.click(screen.getByText("Diagnostics"));
  expect(screen.getByText("platform_configuration_changed")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Verify and resume" }));
  expect(mutate).toHaveBeenCalledTimes(1);
  expect(mutate).toHaveBeenCalledWith({ op: "resume", input: {
    revision: 4, run_id: "r", demand_id: "d", phase: "planning", request_id: expect.any(String),
  } });
});

it("links an old block to the next actionable card in the same run", () => {
  renderWithI18n(view([
    { ...card, status: "replaced", can_answer: false },
    { ...card, id: "other", run_id: "other", comment_id: "elsewhere", subject_revision: 6 },
    { ...card, id: "new", comment_id: "latest", subject_revision: 5 },
  ]));
  expect(screen.queryByText("Verify and resume")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Next" }));
  expect(jump).toHaveBeenCalledWith("latest");
});

it("shows the failed execution reason and retries only the answered card's attempt", () => {
  renderWithI18n(view([{
    ...card, kind: "demand", status: "answered", can_answer: false, retry_actions: ["execution"],
    reply: { reply_id: "r1", actor_id: "u", created_at: "", snapshot: {
      choice: "answer", note: "", selected: [], paths: [], answers: [],
    } },
    execution: {
      status: "failed", reason: "platform_configuration_changed", target_agent: "agent",
      step: "planning", attempt: 2,
    },
  }]));
  expect(screen.getByText(/constitution.md/)).toBeVisible();
  fireEvent.click(screen.getByText("Diagnostics"));
  expect(screen.getByText("platform_configuration_changed")).toBeVisible();
  expect(screen.queryByText("Verify and resume")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(retry).toHaveBeenCalledExactlyOnceWith({
    id: "q", input: { step: "execution", attempt: 2, request_id: expect.any(String) },
  });
});

it("keeps the answer editable and the caret in place during a background poll", () => {
  const items = [{ ...card, kind: "demand", allowed_actions: ["answer"] }];
  const { rerender } = renderWithI18n(view(items));
  const input = screen.getByRole<HTMLInputElement>("textbox");
  input.focus();
  fireEvent.change(input, { target: { value: "补充说明" } });
  input.setSelectionRange(2, 2);
  try {
    poll.fetching = true;
    rerender(view(items));
    expect(input).toBeEnabled();
    expect(input).toHaveFocus();
    expect(input.selectionStart).toBe(2);
  } finally {
    poll.fetching = false;
  }
  rerender(view(items));
  expect(input).toHaveFocus();
  expect(input).toHaveValue("补充说明");
  expect(input.selectionStart).toBe(2);
});
