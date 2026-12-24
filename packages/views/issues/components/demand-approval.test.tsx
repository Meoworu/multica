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
  fireEvent.click(screen.getByRole("button", { name: "Record results only" }));
  expect(submit).toHaveBeenCalledWith(
    expect.objectContaining({ choice: "record_only", report_digest: "report" }),
  );
});
