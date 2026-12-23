// @vitest-environment node
import { beforeEach, expect, it, vi } from "vitest";
import { readGitHead, readGitPackage } from "./resource-git";
import { localRequest } from "./request";
import { ResourceIPC } from "./resource-ipc";

vi.mock("./request", () => ({ localRequest: vi.fn() }));
vi.mock("./resource-git", () => ({ readGitHead: vi.fn(), readGitPackage: vi.fn() }));

const workspace = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const operation = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const candidate = {
  operation_id: operation, candidate_id: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
  git_commit: "a".repeat(40), manifest_sha256: "b".repeat(64),
};
const host = { apiURL: "http://127.0.0.1:8000", url: "http://127.0.0.1:3000" };
const input = {
  action: "install", repository: "git@EXAMPLE.org:Team/pkg", branch: "main", directory: "multica/",
  workspace_id: workspace, trust: true, auto_update: true,
};
const resume = { action: "resume", workspace_id: workspace, runtime_id: workspace, ...candidate };
const pack = { git_commit: candidate.git_commit, manifest: "e30=", files: [] };
const request = vi.mocked(localRequest);

function setup() {
  const active = { downloads: true, current: true };
  const ipc = new ResourceIPC(host, ["multica_csrf=fixture"], () => active.downloads, async () => active.current);
  return { active, ipc };
}

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(readGitPackage).mockResolvedValue(pack);
  vi.mocked(readGitHead).mockResolvedValue(candidate.git_commit);
  request.mockImplementation(async url => {
    if (url.endsWith("/prepare")) return Response.json({ state: "prepared", operation_id: operation });
    if (url.endsWith("/evaluate")) return Response.json({ state: "runtime", ...candidate });
    return Response.json({ state: "cancelled" });
  });
});

it("checks session, workspace, source trust, downloads and admin approval before Git", async () => {
  const { active, ipc } = setup();
  active.downloads = false;
  expect(await ipc.invoke({ action: "status", workspace_id: workspace })).toEqual({ resource_downloads: false });
  await expect(ipc.invoke(input)).resolves.toMatchObject({ state: "failed" });
  active.downloads = true;
  await expect(ipc.invoke({ ...input, trust: false })).resolves.toMatchObject({ state: "failed" });
  await expect(ipc.invoke({ ...input, files: [] })).resolves.toMatchObject({ state: "failed" });
  active.current = false;
  await expect(ipc.invoke(input)).resolves.toMatchObject({ state: "failed" });
  expect(request).not.toHaveBeenCalled();
  active.current = true;
  request.mockResolvedValueOnce(Response.json({ code: "forbidden", error: "Denied" }, { status: 403 }));
  await expect(ipc.invoke(input)).resolves.toMatchObject({ state: "failed", code: "forbidden" });
  expect(readGitPackage).not.toHaveBeenCalled();
});

it("keeps candidate bytes in the host, then resumes with only verified identifiers", async () => {
  const { ipc } = setup();
  await expect(ipc.invoke(input)).resolves.toMatchObject({ state: "runtime" });
  const first = request.mock.calls[0][1]!;
  expect(first.headers).toMatchObject({ "X-Workspace-ID": workspace, "X-CSRF-Token": "fixture" });
  expect(JSON.parse(first.body!)).toEqual({ repository: "ssh://git@example.org/Team/pkg", branch: "main", directory: "multica", trusted: true, auto_update: true });
  expect(JSON.parse(request.mock.calls[1][1]!.body!)).toEqual({ operation_id: operation, ...pack });
  await expect(ipc.invoke({ ...resume, workspace_id: operation })).resolves.toMatchObject({ state: "failed" });
  expect(readGitHead).not.toHaveBeenCalled();
  request.mockResolvedValueOnce(Response.json({ state: "applied" }));
  await expect(ipc.invoke(resume)).resolves.toMatchObject({ state: "applied" });
  expect(JSON.parse(request.mock.calls[2][1]!.body!)).toEqual({ ...candidate, runtime_id: workspace });
  expect(readGitPackage).toHaveBeenCalledTimes(1);
});

it("never submits a stale candidate after a branch change", async () => {
  const { ipc } = setup();
  await ipc.invoke(input);
  vi.mocked(readGitHead).mockResolvedValue("c".repeat(40));
  await expect(ipc.invoke(resume)).resolves.toMatchObject({ state: "failed", code: "conflict" });
  expect(request.mock.calls.filter(([url]) => url.endsWith("/evaluate"))).toHaveLength(1);
});

it("does not submit after the host session changed during Git access", async () => {
  const { active, ipc } = setup();
  vi.mocked(readGitPackage).mockImplementation(async () => { active.current = false; return pack; });
  await expect(ipc.invoke(input)).resolves.toMatchObject({ state: "failed" });
  expect(request).toHaveBeenCalledTimes(1);
});

it("reports safe failure codes without forwarding Git diagnostics", async () => {
  const { ipc } = setup();
  vi.mocked(readGitPackage).mockRejectedValue(new Error("secret"));
  const result = await ipc.invoke(input);
  expect(result).toMatchObject({ state: "failed" });
  expect(request.mock.calls[1][0]).toMatch(/\/result$/);
  expect(JSON.stringify([result, request.mock.calls[1][1]?.body])).not.toContain("secret");
});

const subscription = "dddddddd-dddd-4ddd-8ddd-dddddddddddd";
const target = { subscription_id: subscription, workspace_id: workspace, revision: 1 };
const remote = { repository: input.repository, branch: "main", directory: "multica" };
const pending = { state: "pending", ...candidate, revision: 1, subscription_id: subscription };
const detail = { id: subscription, authorized: true, revision: 1, ...remote, pending };
const prepared = { ...remote, operation_id: operation, state: "prepared" };

it("checks only the prepared source, coalesces repeated clicks, then applies the pending version", async () => {
  const { ipc } = setup();
  request.mockResolvedValueOnce(Response.json(prepared)).mockResolvedValueOnce(Response.json(pending));
  const check = () => ipc.invoke({ action: "check", ...target });
  await expect(Promise.all([check(), check()])).resolves.toEqual([pending, pending]);
  expect(readGitPackage).toHaveBeenCalledTimes(1);
  expect(JSON.parse(request.mock.calls[0][1]!.body!)).toEqual({ automatic: false, subscription_id: subscription, revision: 1 });
  request.mockResolvedValueOnce(Response.json(detail)).mockResolvedValueOnce(Response.json({ state: "applied" }));
  await expect(ipc.invoke({ action: "decision", ...target, ...candidate, decision: "apply" })).resolves.toMatchObject({ state: "applied" });
  expect(readGitHead).toHaveBeenCalledTimes(1);
  expect(request.mock.calls.at(-1)?.[0]).toMatch(/\/decision$/);
});

it("cancels the in-flight check on local removal", async () => {
  const { ipc } = setup();
  request.mockResolvedValueOnce(Response.json(prepared)).mockResolvedValueOnce(Response.json({ state: "removed" }));
  const started = Promise.withResolvers<void>();
  vi.mocked(readGitPackage).mockImplementationOnce(async (_source, signal) => {
    started.resolve();
    return new Promise((_resolve, reject) => signal.addEventListener("abort", () => reject(new Error("cancelled"))));
  });
  const result = ipc.invoke({ action: "check", ...target });
  await started.promise;
  await expect(ipc.invoke({ action: "remove", ...target })).resolves.toMatchObject({ state: "removed" });
  await expect(result).resolves.toMatchObject({ state: "failed" });
  expect(request.mock.calls.some(([, init]) => init?.method === "DELETE")).toBe(true);
  expect(request.mock.calls.some(([url]) => url.endsWith("/evaluate"))).toBe(false);
});

it("does not apply changed or unauthorized candidates and supports pausing offline", async () => {
  const { active, ipc } = setup();
  request.mockResolvedValueOnce(Response.json({ ...detail, authorized: false }));
  await expect(ipc.invoke({ action: "decision", ...target, ...candidate, decision: "apply" })).resolves.toMatchObject({ state: "failed" });
  expect(readGitHead).not.toHaveBeenCalled();
  active.downloads = false;
  request.mockResolvedValueOnce(Response.json({ state: "applied" }));
  await expect(ipc.invoke({ action: "toggle", ...target, auto_update: false })).resolves.toMatchObject({ state: "applied" });
  expect(request.mock.calls.at(-1)?.[1]?.method).toBe("PATCH");
});

it("retains a trusted source while a removed subscription waits for confirmation", async () => {
  const { ipc } = setup();
  request.mockResolvedValueOnce(Response.json({ ...prepared, subscription_id: subscription, revision: 1 }))
    .mockResolvedValueOnce(Response.json(pending))
    .mockResolvedValueOnce(Response.json({ state: "applied" }));
  await expect(ipc.invoke(input)).resolves.toMatchObject(pending);
  await expect(ipc.invoke({ action: "decision", ...target, ...candidate, decision: "apply" })).resolves.toMatchObject({ state: "applied" });
  expect(request.mock.calls[2][0]).toMatch(/\/decision$/);
});

it("checks only the current admin's grants on background startup", async () => {
  const { ipc } = setup();
  const notified = vi.fn();
  request.mockResolvedValueOnce(Response.json([{ id: workspace }]))
    .mockResolvedValueOnce(Response.json([{ ...detail, pending: null, auto_update: true }]))
    .mockResolvedValueOnce(Response.json({ ...prepared, subscription_id: subscription, revision: 1 }))
    .mockResolvedValueOnce(Response.json({ state: "applied" }));
  try {
    ipc.start(() => true, notified);
    await vi.waitFor(() => expect(notified).toHaveBeenCalledOnce());
    expect(JSON.parse(request.mock.calls[2][1]!.body!)).toEqual({ automatic: true, subscription_id: subscription, revision: 1 });
  } finally { ipc.dispose(); }
});

it("checks the selected branch again when applying a saved switch after restart", async () => {
  const branch = "release/test";
  const preview = { ...pending, branch };
  request.mockResolvedValueOnce(Response.json({ ...prepared, branch })).mockResolvedValueOnce(Response.json(preview));
  await expect(setup().ipc.invoke({ action: "check", ...target, branch })).resolves.toMatchObject(preview);
  expect(JSON.parse(request.mock.calls[0][1]!.body!)).toMatchObject({ branch, automatic: false });
  expect(readGitPackage).toHaveBeenCalledWith(expect.objectContaining({ branch }), expect.anything());
  request.mockResolvedValueOnce(Response.json({ ...detail, pending: preview })).mockResolvedValueOnce(Response.json({ state: "applied" }));
  await expect(setup().ipc.invoke({ action: "decision", ...target, ...candidate, decision: "apply" })).resolves.toMatchObject({ state: "applied" });
  expect(readGitHead).toHaveBeenCalledWith(expect.objectContaining({ branch }), expect.anything());
});

it("does not read the previous branch when the server ignores a switch", async () => {
  const { ipc } = setup();
  request.mockResolvedValueOnce(Response.json(prepared));
  await expect(ipc.invoke({ action: "check", ...target, branch: "release/test" })).resolves.toMatchObject({ state: "failed" });
  expect(readGitPackage).not.toHaveBeenCalled();
  expect(request.mock.calls.at(-1)?.[0]).toMatch(/\/result$/);
});

it("refreshes the selected branch instead of applying a stale switch when its head moves", async () => {
  const { ipc } = setup();
  const branch = "release/test";
  const next = "d".repeat(40);
  vi.mocked(readGitHead).mockResolvedValueOnce(next);
  vi.mocked(readGitPackage).mockResolvedValueOnce({ ...pack, git_commit: next });
  request.mockResolvedValueOnce(Response.json({ ...detail, pending: { ...pending, branch } }))
    .mockResolvedValueOnce(Response.json({ state: "failed" }))
    .mockResolvedValueOnce(Response.json({ ...prepared, branch }))
    .mockResolvedValueOnce(Response.json({ ...pending, branch, git_commit: next }));
  await expect(ipc.invoke({ action: "decision", ...target, ...candidate, decision: "apply" }))
    .resolves.toMatchObject({ state: "pending", branch, git_commit: next });
  expect(JSON.parse(request.mock.calls[2][1]!.body!)).toMatchObject({ branch, automatic: false });
  expect(request.mock.calls.some(([url]) => url.endsWith("/decision"))).toBe(false);
});
