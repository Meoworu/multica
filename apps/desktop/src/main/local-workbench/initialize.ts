import { parseWithFallback } from "@multica/core/api/schema";
import { WorkspaceListItemSchema } from "@multica/core/api/schemas";
import { paths } from "@multica/core/paths";
import type { LocalManager } from "./manager";
import { localRequest } from "./request";

interface Workspace { id: string; slug: string; name: string; created_at: string }
export interface BlankInitialization {
  version: 1;
  workspaceId: string;
  requestId: string;
  status: "skipped";
  path: string;
}

export async function initializeBlankWorkspace(manager: LocalManager, cookies: string[], templateId?: string, preferredWorkspaceSlug?: string): Promise<BlankInitialization> {
  if (templateId) throw new Error("This local edition supports blank workspaces only");
  const cookie = cookies.map((header) => header.split(";")[0]).join("; ");
  const csrf = cookies.find((header) => header.startsWith("multica_csrf_session=")) ?? cookies.find((header) => header.startsWith("multica_csrf="));
  const token = csrf?.split(";")[0].split("=").slice(1).join("=") ?? "";
  const request = async (path: string, method = "GET", body?: unknown) => {
    const response = await localRequest(`${manager.apiURL}${path}`, {
      method, headers: { Cookie: cookie, Origin: manager.url, "X-CSRF-Token": token, "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body), timeout: 15_000,
    });
    if (!response.ok) throw new Error("Blank workspace initialization failed. Local data was retained; choose Start / Retry.");
    return response;
  };
  const listed = await request("/api/workspaces");
  const workspaces = parseWithFallback<Workspace[] | null>(await listed.json(), WorkspaceListItemSchema.array(), null, { endpoint: "local.workspaces" });
  if (workspaces === null) throw new Error("Unexpected workspace response; initialization stopped without creating another workspace");
  let workspace = workspaces.find((candidate) => candidate.slug === preferredWorkspaceSlug) ?? workspaces[0];
  if (!workspace) {
    const created = await request("/api/workspaces", "POST", { name: "Local Workbench", slug: `workbench-${manager.instance.id.slice(0, 8)}` });
    const parsed = parseWithFallback<Workspace | null>(await created.json(), WorkspaceListItemSchema, null, { endpoint: "local.workspace.create" });
    if (!parsed) throw new Error("Unexpected initialization response; choose Start / Retry to find the persisted workspace");
    workspace = parsed;
  }
  if (!/^[a-z0-9][a-z0-9-]*$/.test(workspace.slug)) throw new Error("Unsupported workspace route");
  await request("/api/me/onboarding/complete", "POST", { completion_path: "skip_existing", workspace_id: workspace.id });
  return { version: 1, workspaceId: workspace.id, requestId: manager.instance.id, status: "skipped", path: paths.workspace(workspace.slug).issues() };
}
