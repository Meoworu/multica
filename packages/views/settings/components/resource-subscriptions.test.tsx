import userEvent from "@testing-library/user-event";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { resourceCard as card, mountResourceTab } from "./resource-test-helper";

const reads = vi.hoisted(() => ({
  listResourceSubscriptions: vi.fn(),
  getResourceSubscription: vi.fn(),
}));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: reads,
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", slug: "acme" }),
}));

const success = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { success, error: vi.fn(), info: vi.fn() } }));

const invoke = vi.fn();

function addSource() {
  fireEvent.click(screen.getByRole("button", { name: "Add Git repository" }));
  fireEvent.change(screen.getByRole("textbox", { name: "Repository" }), { target: { value: card.repository } });
  fireEvent.click(screen.getByRole("checkbox", { name: /trust/i }));
  fireEvent.click(screen.getByRole("button", { name: "Install" }));
}

beforeEach(() => {
  vi.resetAllMocks();
  reads.listResourceSubscriptions.mockResolvedValue([]);
  invoke.mockResolvedValue({ resource_downloads: true });
});

describe("ResourceSubscriptionsTab", () => {
  it("offers Add on an empty workspace, with no Git access when downloads are disabled", async () => {
    invoke.mockResolvedValue({ resource_downloads: false });
    mountResourceTab(invoke);
    expect(await screen.findByText(/Allow Optional Resource Downloads/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add Git repository" })).toBeDisabled();
    expect(invoke.mock.calls.map(([input]) => input.action)).toEqual(["status"]);
  });

  it("supports keyboard entry, revokes trust after source edits, and returns focus on Escape", async () => {
    const user = userEvent.setup();
    mountResourceTab(invoke);
    expect(await screen.findByText("No resource packs yet.")).toBeInTheDocument();
    const add = screen.getByRole("button", { name: "Add Git repository" });
    add.focus();
    await user.keyboard("{Enter}");
    const repo = await screen.findByRole("textbox", { name: "Repository" });
    await waitFor(() => expect(repo).toHaveFocus());
    const trust = screen.getByRole("checkbox", { name: /trust/i });
    await user.click(trust);
    await user.type(repo, "ssh");
    expect(trust).not.toBeChecked();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(add).toHaveFocus());
  });

  it("offers a local retry after an unreadable list", async () => {
    reads.listResourceSubscriptions.mockRejectedValueOnce(new Error("offline"));
    mountResourceTab(invoke);
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No resource packs yet.")).toBeInTheDocument();
    expect(invoke.mock.calls.every(([request]) => request.action === "status")).toBe(true);
  });

  it("keeps a single card on a duplicate installation and lists files and workflow roles", async () => {
    reads.listResourceSubscriptions.mockResolvedValue([card]);
    reads.getResourceSubscription.mockResolvedValue({
      ...card,
      workflow_roles: { flow: [{ role: "Reviewer", name: "Local Reader", agent_id: "agent-1" }] },
      resources: [
        { id: "skill", key: "sample", name: "Sample", kind: "skill", files: ["scripts/read.js"], bindings: [] },
        { id: "flow", key: "flow", name: "Flow", kind: "workflow", files: [], version: "2", steps: [{ status_key: "todo" }, { status_key: "done" }], bindings: ["Reviewer"] },
      ],
    });
    invoke.mockImplementation(async ({ action }) => action === "status"
      ? { resource_downloads: true }
      : { state: "duplicate", subscription_id: card.id });
    mountResourceTab(invoke);
    await screen.findByText("Fixture");
    addSource();
    await waitFor(() => expect(invoke).toHaveBeenCalledWith(expect.objectContaining({
      action: "install", workspace_id: "ws-1", repository: card.repository, directory: "multica", branch: "main",
    })));
    expect(screen.getAllByText("Fixture")).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "View details" }));
    expect(await screen.findByText(/scripts\/read\.js/)).toBeInTheDocument();
    expect(screen.getByText("Reviewer → Local Reader · agent-1")).toBeInTheDocument();
    expect(screen.getByText("todo → done")).toBeInTheDocument();
  });

  it.each(["resume", "cancel"])("can %s the original runtime candidate without a second install", async (action) => {
    invoke.mockImplementation(async ({ action }) => {
      if (action === "status") return { resource_downloads: true };
      if (action === "install") return {
        state: "runtime", operation_id: "op", candidate_id: "candidate",
        git_commit: card.git_commit, manifest_sha256: card.manifest_sha256,
        changes: ["+ Analysis · 1", "= analysis/todo · todo → Reader", "! started → done · Delivery"],
        runtimes: [{ id: "rt", name: "My runtime" }],
      };
      return { state: action === "resume" ? "applied" : "cancelled", reason: "reader: ignored max_concurrent_tasks" };
    });
    mountResourceTab(invoke);
    await waitFor(() => expect(screen.getByRole("button", { name: "Add Git repository" })).toBeEnabled());
    addSource();
    await screen.findByText("My runtime");
    expect(screen.getByText("= analysis/todo · todo → Reader")).toBeInTheDocument();
    expect(screen.getByText("! started → done · Delivery")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: action === "resume" ? "Continue" : "Cancel" }));
    await waitFor(() => expect(invoke).toHaveBeenCalledWith(expect.objectContaining({
      action, operation_id: "op", workspace_id: "ws-1",
      ...(action === "resume" ? { runtime_id: "rt", candidate_id: "candidate" } : {}),
    })));
    expect(invoke.mock.calls.filter(([input]) => input.action === "install")).toHaveLength(1);
    if (action === "resume") {
      await waitFor(() => expect(success).toHaveBeenCalledWith(expect.any(String), { description: "reader: ignored max_concurrent_tasks" }));
    }
  });

  it("does not submit a candidate when there are no compatible runtimes", async () => {
    invoke.mockImplementation(async ({ action }) => action === "status" ? { resource_downloads: true } : {
      state: "runtime", operation_id: "op", candidate_id: "candidate", runtimes: [],
    });
    mountResourceTab(invoke);
    await waitFor(() => expect(screen.getByRole("button", { name: "Add Git repository" })).toBeEnabled());
    addSource();
    expect(await screen.findByText(/no compatible runtime/i)).toBeInTheDocument();
    expect(invoke.mock.calls.map(([input]) => input.action)).toEqual(["status", "install"]);
  });
});
