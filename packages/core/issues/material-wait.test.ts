// @vitest-environment node
import { expect, it } from "vitest";
import { materialWaitReason } from "./material-wait";

it("uses only a current execution's verified completion wait", () => {
  const task = { id: "task", status: "completed", result: { material_wait: { reason: "ui-save", question_id: "task", revision: 1 } } };
  expect(materialWaitReason(task)).toBe("ui-save");
  expect(materialWaitReason({ ...task, status: "failed" })).toBeUndefined();
  expect(materialWaitReason({ ...task, id: "other" })).toBeUndefined();
  for (const result of [null, {}, { material_wait: { reason: "future" } }]) expect(materialWaitReason({ ...task, result })).toBeUndefined();
});
