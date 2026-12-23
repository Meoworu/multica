import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { resourceCard, mountResourceTab, pending } from "./resource-test-helper";

const reads = vi.hoisted(() => ({ listResourceSubscriptions: vi.fn() }));
const feedback = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock("sonner", () => ({ toast: feedback }));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()), api: reads,
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", slug: "acme" }),
}));

const invoke = vi.fn();
const check = () => screen.getByRole("button", { name: "Check for updates" });
beforeEach(() => {
  vi.resetAllMocks();
  reads.listResourceSubscriptions.mockResolvedValue([resourceCard]);
  invoke.mockResolvedValueOnce({ resource_downloads: true });
});

describe("Resource updates", () => {
  it("sends a workspace-scoped toggle with the current revision", async () => {
    invoke.mockResolvedValue({ state: "applied" });
    mountResourceTab(invoke);
    fireEvent.click(await screen.findByRole("switch", { name: "Automatic updates" }));
    await waitFor(() => expect(invoke).toHaveBeenLastCalledWith({
      action: "toggle", subscription_id: "pack", workspace_id: "ws-1", revision: 1, auto_update: true,
    }));
  });

  it("requires a manual decision bound to the exact candidate", async () => {
    invoke.mockResolvedValueOnce(pending).mockResolvedValueOnce({ state: "applied" });
    mountResourceTab(invoke);
    await screen.findByText("Fixture");
    fireEvent.click(check());
    expect(await screen.findByText(/scripts\/read\.js/)).toBeInTheDocument();
    expect(invoke).toHaveBeenCalledTimes(2);
    fireEvent.click(screen.getByRole("button", { name: "Apply update" }));
    await waitFor(() => expect(invoke).toHaveBeenLastCalledWith({
      action: "decision", decision: "apply", operation_id: pending.operation_id, workspace_id: "ws-1",
      candidate_id: pending.candidate_id, git_commit: pending.git_commit, manifest_sha256: pending.manifest_sha256,
      subscription_id: pending.subscription_id, revision: pending.revision,
    }));
    await waitFor(() => expect(feedback.success).toHaveBeenCalledTimes(1));
  });

  it("allows retry after failure and reports completion after the tab unmounts", async () => {
    const next = Promise.withResolvers<unknown>();
    invoke.mockRejectedValueOnce(new Error("offline")).mockImplementationOnce(() => next.promise);
    const tab = mountResourceTab(invoke);
    await screen.findByText("Fixture");
    fireEvent.click(check());
    await waitFor(() => expect(feedback.error).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(check()).toBeEnabled());
    fireEvent.click(check());
    await waitFor(() => expect(invoke).toHaveBeenCalledTimes(3));
    tab.unmount();
    next.resolve({ state: "failed" });
    await waitFor(() => expect(feedback.error).toHaveBeenCalledTimes(2));
  });
});

it("previews a different branch and cancels without pausing automatic updates", async () => {
  invoke.mockResolvedValueOnce({ ...pending, branch: "release/test", changes: ["Git · main → release/test"] })
    .mockResolvedValueOnce({ state: "cancelled" });
  mountResourceTab(invoke);
  fireEvent.click(await screen.findByRole("button", { name: "Switch branch" }));
  const review = await screen.findByRole("button", { name: "Review changes" });
  expect(review).toBeDisabled();
  fireEvent.change(screen.getByRole("textbox", { name: "Branch" }), { target: { value: "release/test" } });
  fireEvent.click(review);
  expect(await screen.findByText("Git · main → release/test")).toBeInTheDocument();
  expect(invoke).toHaveBeenLastCalledWith({
    action: "check", workspace_id: "ws-1", subscription_id: "pack", revision: 1, branch: "release/test",
  });
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(invoke).toHaveBeenLastCalledWith({
    action: "cancel", workspace_id: "ws-1", subscription_id: "pack", operation_id: pending.operation_id,
  }));
});
