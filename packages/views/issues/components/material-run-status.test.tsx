import { expect, it } from "vitest";
import { screen } from "@testing-library/react";
import type { AgentTask } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { useStatusLabel } from "./task-run-labels";
import { TaskStatusIcon } from "./task-status-icon";

function Status({ reason, status = "completed" }: { reason: string; status?: AgentTask["status"] }) {
  const task = { id: "execution", status, result: { material_wait: { reason, question_id: "execution", revision: 1 } } } as AgentTask;
  return <div><TaskStatusIcon status={status} task={task} /><span>{useStatusLabel(status, task)}</span></div>;
}

it.each([
  ["feishu-auth", "等待飞书授权"],
  ["ui-save", "等待保存 UI 物料"],
  ["materials-conflict", "等待核实物料目录"],
  ["materials-review", "等待用户确认或操作"],
])("renders %s as a human wait on shared run surfaces", (reason, label) => {
  const { container } = renderWithI18n(<Status reason={reason} />, { locale: "zh-Hans" });
  expect(screen.getByText(label)).toBeVisible();
  expect(container.querySelector(".text-warning")).not.toBeNull();
  expect(container.querySelector(".text-destructive")).toBeNull();
});

it("preserves real execution failures even if a result contains wait metadata", () => {
  const { container } = renderWithI18n(<Status status="failed" reason="ui-save" />);
  expect(container.querySelector(".text-destructive")).not.toBeNull();
  expect(screen.queryByText("Waiting for UI to be saved")).toBeNull();
});
