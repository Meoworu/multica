import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { resourceCard, mountResourceTab, pending } from "./resource-test-helper";

const reads = vi.hoisted(() => ({ listResourceSubscriptions: vi.fn() }));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()), api: reads,
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", slug: "acme" }),
}));

const invoke = vi.fn();
beforeEach(() => {
  vi.resetAllMocks();
  reads.listResourceSubscriptions.mockResolvedValue([resourceCard]);
  invoke.mockResolvedValueOnce({ resource_downloads: true });
});

describe("Resource conflicts and removal", () => {
  it.each(["keep", "apply"])("requires an explicit %s decision on a background conflict", async (decision) => {
    reads.listResourceSubscriptions.mockResolvedValue([{ ...resourceCard, pending }]);
    invoke.mockResolvedValue({ state: "applied" });
    mountResourceTab(invoke);
    expect(await screen.findByText("Awaiting confirmation")).toBeInTheDocument();
    fireEvent.click(await screen.findByRole("button", { name: "Review changes" }));
    expect(await screen.findByText(/scripts\/read\.js/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: decision === "keep" ? "Keep current version" : "Apply update" }));
    await waitFor(() => expect(invoke).toHaveBeenLastCalledWith(expect.objectContaining({
      action: "decision", decision, candidate_id: pending.candidate_id,
    })));
  });

  it("can resume a runtime choice from a background check", async () => {
    reads.listResourceSubscriptions.mockResolvedValue([{ ...resourceCard, pending: {
      ...pending, state: "runtime", runtimes: [{ id: "rt", name: "Compatible" }],
    } }]);
    invoke.mockResolvedValue({ state: "applied" });
    mountResourceTab(invoke);
    fireEvent.click(await screen.findByRole("button", { name: "Choose a runtime" }));
    fireEvent.click(await screen.findByRole("button", { name: "Continue" }));
    await waitFor(() => expect(invoke).toHaveBeenLastCalledWith(expect.objectContaining({
      action: "resume", runtime_id: "rt", subscription_id: "pack", operation_id: pending.operation_id,
    })));
  });

  it("keeps installed resources on cancellation and failed removal", async () => {
    invoke.mockResolvedValue({ state: "failed" });
    mountResourceTab(invoke);
    fireEvent.click(await screen.findByRole("button", { name: "Remove subscription" }));
    expect(await screen.findByText(/remain available/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(invoke).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Remove subscription" }));
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Remove subscription" }));
    await waitFor(() => expect(invoke).toHaveBeenLastCalledWith({
      action: "remove", revision: resourceCard.revision, subscription_id: "pack", workspace_id: "ws-1",
    }));
    expect(screen.getByText("Fixture")).toBeInTheDocument();
  });

  it("requires trust again when re-adding a removed source", async () => {
    reads.listResourceSubscriptions.mockResolvedValue([]);
    mountResourceTab(invoke);
    const add = await screen.findByRole("button", { name: "Add Git repository" });
    await waitFor(() => expect(add).toBeEnabled());
    fireEvent.click(add);
    expect(screen.getByRole("checkbox", { name: /trust/i })).not.toBeChecked();
    expect(screen.getByRole("button", { name: "Install" })).toBeDisabled();
  });
});
