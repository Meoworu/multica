import { test, expect } from "@playwright/test";
import { randomUUID } from "node:crypto";
import { createTestApi } from "./helpers";

// Only the project and issue are persisted. Intercept every demand action;
// no client in this browser test can dispatch an agent or push a branch.
test("a local issue previews its PMO branch and binds approval to the displayed history", async ({ page }) => {
  test.setTimeout(150_000);
  const api = await createTestApi();
  try {
    const ws = (await api.getWorkspaces())[0]!;
    const project = await api.createProject("Worktree preview");
    const issue = await api.createIssue("Check demand workspace", { project_id: project.id });
    const daemon = randomUUID();
    const resource = randomUUID();
    await page.addInitScript(({token,daemon}) => {
      localStorage.setItem("multica_token", token!);
      localStorage.setItem("multica:chat:isOpen", "false");
      Object.defineProperty(window, "daemonAPI", { value: {
        getStatus: async () => ({state:"running",daemonId:daemon,tools:["codex"]}),
      } });
    }, {token: api.getToken(),daemon});
    await page.route("**/api/projects/*/resources", route => route.fulfill({ json: {
      resources: [{ id: resource, project_id: project.id, resource_type: "local_directory",
        resource_ref: { daemon_id: daemon, local_path: "/fixture", execution_mode: "worktree" } }], total: 1,
    } }));
    const digest = "a".repeat(64);
    const sha = "b".repeat(40);
    let started = false;
    const record = {
      id: randomUUID(), resource_id: resource, daemon_id: daemon, actor_id: issue.creator_id,
      workspace_id: ws.id, issue_id: issue.id, run_id: randomUUID(), revision: 12, round: 1,
      owner: "flash", status: "awaiting_user", phase: "confirm", preview: false,
      pmo: "FD-123", branch: "FD-123", remote: "origin",
      state: { worktree: "/fixture/managed/tree", role_key: "manual-test",
        report_digest: digest, head: sha, candidate_tree: sha, publish_scope: digest,
        final_digest: digest, acceptance: "manual", acceptance_result: "passed",
        history: [{ sha, author: "Fixture", title: "Local change" }] },
    };
    const changes: Record<string, unknown>[] = [];
    await page.route("**/api/issues/*/demand**", route => {
      if (route.request().method() === "POST") {
        changes.push(route.request().postDataJSON());
        started = true;
      }
      return route.fulfill({ contentType: "application/json", body: JSON.stringify(started ? record : null) });
    });
    await page.goto(`/${ws.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    await page.getByText("Demand workspace", {exact:true}).click({timeout:60_000});
    await page.getByLabel("PMO", {exact:true}).fill("FD-123");
    await expect(page.getByText("origin/FD-123", {exact:true})).toBeVisible();
    await page.getByRole("button", {name:"Start Flash"}).click();
    const publish = page.getByRole("button", {name:"Commit and push to origin/FD-123"});
    await expect(publish).toBeDisabled();
    expect(changes[0]).toMatchObject({ pmo:"FD-123", branch_number:"", entry:"flash",resource_id:resource });
    await page.getByText("Also publish the commits above").click();
    await expect(publish).toBeEnabled();
    await publish.click();
    await expect.poll(() => changes.length).toBe(2);
    expect(changes[1]).toMatchObject({ choice:"approve", include_history:true, revision:12,
      demand_id:record.id, run_id:record.run_id, publish_scope:digest, candidate_tree:sha });
  } finally {
    await api.cleanup();
  }
});
