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
      screen.getByRole("button", {
        name: diff ? "Accept and commit locally" : "Accept without a commit",
      }),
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
  expect(screen.getAllByRole("button")).toHaveLength(2);
  fireEvent.click(screen.getByRole("button", { name: "Test later" }));
  expect(submit).toHaveBeenCalledTimes(1);
  expect(submit).toHaveBeenCalledWith(
    expect.objectContaining({ choice: "defer_self_test", round: 0 }),
  );
});
