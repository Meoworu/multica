import { expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import type { Demand } from "@multica/core/issues";
import { renderWithI18n } from "../../test/i18n";
import { DemandApproval } from "./demand-approval";

it.each(["", "diff --git a/button b/button"])("requires manual approval for %j", (diff) => {
  const submit = vi.fn();
  const item = {
    phase: "confirm", status: "awaiting_user", branch: "FD-7", run_id: "run",
    state: { head: "base", candidate_tree: "tree", diff },
  } as Demand;
  renderWithI18n(<DemandApproval item={item} submit={submit} />);
  expect(submit).not.toHaveBeenCalled();
  if (diff) expect(screen.getByText(diff)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", {
    name: diff ? "Accept and commit locally" : "Accept without a commit",
  }));
  expect(submit).toHaveBeenCalledWith({ choice: "approve", head: "base", candidate_tree: "tree" });
});
