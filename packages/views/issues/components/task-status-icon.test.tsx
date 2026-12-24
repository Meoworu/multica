import { expect, it } from "vitest";
import { screen } from "@testing-library/react";
import type { AgentTask } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { useStatusLabel } from "./task-run-labels";
import { TaskStatusIcon } from "./task-status-icon";

function Status({ status = "completed" }: { status?: AgentTask["status"] }) {
  return <div><TaskStatusIcon status={status} /><span>{useStatusLabel(status)}</span></div>;
}

it("shows the execution result independently of report text", () => {
  const { container } = renderWithI18n(<Status />);
  expect(container.querySelector(".text-success")).not.toBeNull();
  expect(container.querySelector(".text-warning")).toBeNull();
});

it("preserves real execution failures on run surfaces", () => {
  const { container } = renderWithI18n(<Status status="failed" />);
  expect(container.querySelector(".text-destructive")).not.toBeNull();
  expect(screen.queryByText("Waiting for UI to be saved")).toBeNull();
});
