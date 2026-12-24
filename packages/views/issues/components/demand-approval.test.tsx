import { expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import type { Demand } from "@multica/core/issues";
import { renderWithI18n } from "../../test/i18n";
import { DemandApproval } from "./demand-approval";

it.each(["", "diff --git a/button b/button"])(
  "requires manual approval for %j",
  (diff) => {
    const submit = vi.fn();
    const item = {
      phase: "review",
      status: "awaiting_user",
      branch: "FD-7",
      run_id: "run",
      state: {
        manual: {
          stage: "report",
          available_actions: ["record_only", "accept_commit"],
          round: 1,
          digest: "abc",
          report_digest: "report",
          pending: [],
          paths: [
            {
              id: "p",
              name: "Search",
              steps: ["Open"],
              assertions: [
                {
                  id: "a",
                  result: "passed",
                  expected: "Result",
                  sources: ["S1"],
                  required: true,
                },
              ],
            },
          ],
        },
        head: "base",
        candidate_tree: "tree",
        diff,
      },
    } as unknown as Demand;
    renderWithI18n(<DemandApproval item={item} submit={submit} />);
    expect(submit).not.toHaveBeenCalled();
    if (diff) expect(screen.getByText(diff)).toBeTruthy();
    fireEvent.click(
      screen.getByText(
        diff ? "Accept and commit locally" : "Accept without a commit",
      ),
    );
    fireEvent.click(screen.getByTestId("agent-question-submit"));
    expect(submit).toHaveBeenCalledWith(
      expect.objectContaining({
        choice: "accept_commit",
        head: "base",
        candidate_tree: "tree",
        report_digest: "report",
      }),
    );
  },
);

it("offers only two choices after review and defers without starting tests", () => {
  const submit = vi.fn();
  const item = {
    status: "awaiting_user",
    phase: "review",
    run_id: "run",
    state: {
      head: "head",
      candidate_tree: "tree",
      manual: { stage: "choice", round: 0 },
    },
  } as unknown as Demand;
  renderWithI18n(<DemandApproval item={item} submit={submit} />);
  expect(screen.getAllByRole("radio")).toHaveLength(2);
  fireEvent.click(screen.getByText("Test later"));
  fireEvent.click(screen.getByTestId("agent-question-submit"));
  expect(submit).toHaveBeenCalledTimes(1);
  expect(submit).toHaveBeenCalledWith(
    expect.objectContaining({ choice: "defer_self_test", round: 0 }),
  );
});

it("separates saving from final local approval", () => {
  const submit = vi.fn();
  const item = {
    status: "verifying",
    run_id: "r",
    branch: "FD-7",
    state: {
      interaction: true,
      head: "head",
      candidate_tree: "tree",
      manual: {
        stage: "path",
        round: 2,
        digest: "d",
        pending: ["a", "b"],
        paths: ["a", "b"].map((id) => ({
          id,
          name: id,
          steps: ["open"],
          assertions: [{ id, expected: "visible", required: true }],
        })),
      },
    },
  } as unknown as Demand;
  renderWithI18n(<DemandApproval item={item} submit={submit} />);
  const radios = screen.getAllByRole("radio");
  expect(radios).toHaveLength(6);
  fireEvent.click(radios[0]!);
  fireEvent.click(radios[3]!);
  expect(submit).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("Save draft"));
  expect(submit.mock.calls[0]?.[0]).toMatchObject({
    choice: "save_manual_draft",
  });
  expect(submit.mock.calls[0]?.[0]).not.toHaveProperty("final_action");
  fireEvent.click(screen.getByText("Save draft"));
  expect(submit.mock.calls[0]).toEqual(submit.mock.calls[1]);
});

it.each([
  ["Pass", "Submit results", "report_only"],
  ["Skip", "Submit results", "report_only"],
])("sends the final intent for %s", (label, button, action) => {
  const submit = vi.fn();
  const item = {
    status: "verifying",
    run_id: "r",
    branch: "FD-7",
    state: {
      interaction: true,
      head: "head",
      candidate_tree: "tree",
      manual: {
        stage: "path",
        round: 2,
        digest: "d",
        draft_revision: 3,
        pending: ["a"],
        paths: [
          {
            id: "a",
            name: "one",
            steps: ["open"],
            assertions: [{ id: "a1", expected: "visible", required: true }],
          },
        ],
      },
    },
  } as unknown as Demand;
  renderWithI18n(<DemandApproval item={item} submit={submit} />);
  fireEvent.click(screen.getByRole("radio", { name: label }));
  if (label === "Skip")
    fireEvent.click(screen.getByText("Environment unavailable"));
  fireEvent.click(screen.getByRole("button", { name: button }));
  expect(submit).toHaveBeenCalledWith(
    expect.objectContaining({
      choice: "submit_manual_batch",
      draft_revision: 3,
      final_action: action,
    }),
  );
});

it("requires a separate explicit report decision even when all checks pass", () => {
  const submit = vi.fn();
  const item = {
    phase: "manual-test",
    status: "awaiting_user",
    branch: "FD-7",
    run_id: "run",
    state: {
      interaction: true,
      head: "base",
      candidate_tree: "tree",
      diff: "change",
      manual: {
        stage: "report",
        round: 1,
        digest: "list",
        report_digest: "report",
        available_actions: ["record_only", "accept_commit"],
        pending: [],
        paths: [
          {
            id: "p",
            name: "Search",
            steps: ["Open"],
            assertions: [
              {
                id: "a",
                result: "passed",
                expected: "Result",
                sources: ["S1"],
                required: true,
              },
            ],
          },
        ],
      },
    },
  } as unknown as Demand;
  renderWithI18n(<DemandApproval item={item} submit={submit} />);
  expect(submit).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("Record results only"));
  expect(submit).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: /Submit|Continue/ }));
  expect(submit).toHaveBeenCalledWith(
    expect.objectContaining({ choice: "record_only", report_digest: "report" }),
  );
});

it("continues deferred verification on the current candidate without reassigning the issue", () => {
  const submit = vi.fn();
  const item = {
    status: "deferred",
    phase: "review",
    run_id: "run",
    state: {
      interaction: true,
      head: "head",
      candidate_tree: "tree",
      manual: { stage: "deferred", round: 0 },
    },
  } as unknown as Demand;
  renderWithI18n(<DemandApproval item={item} submit={submit} />);
  expect(screen.queryByText("Test later")).toBeNull();
  fireEvent.click(screen.getByText("Continue manual verification"));
  expect(submit).not.toHaveBeenCalled();
  fireEvent.click(screen.getByTestId("agent-question-submit"));
  expect(submit).toHaveBeenCalledWith(
    expect.objectContaining({ choice: "start_manual", candidate_tree: "tree" }),
  );
});
