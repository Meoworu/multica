import { constants } from "node:fs";
import { access, readFile, realpath, stat, rm } from "node:fs/promises";
import { join } from "node:path";
import { z } from "zod";
import { privateDir } from "./installation";
import { writePrivateJSON } from "./config";

export const resourceSchema = z.object({
  id: z.string().uuid(), workspace_id: z.string(), project_id: z.string(), resource_type: z.literal("local_directory"),
  resource_ref: z.object({ daemon_id: z.string(), local_path: z.string(), execution_mode: z.enum(["in_place", "worktree"]).optional() }),
});

async function directory(path: string) {
  const canonical = await realpath(path);
  await access(canonical, constants.R_OK | constants.W_OK | constants.X_OK);
  const info = await stat(canonical);
  if (!info.isDirectory()) throw new Error("Not a directory");
  return { path: canonical };
}

export class DirectoryGrants {
  private choice?: { path: string };
  constructor(private root: string, private workspace: string, private device: string) {}
  async select(path: string) {
    this.cancel();
    this.choice = await directory(path);
    return this.choice.path;
  }
  cancel() { this.choice = undefined; }
  async selected(path: string) {
    const choice = this.choice;
    return choice?.path === path && (await directory(path)).path === choice.path && this.choice === choice;
  }
  async confirm(path: string, data: unknown) {
    const selection = this.choice;
    this.cancel();
    const resource = resourceSchema.parse(data);
    if (!selection || selection.path !== path || resource.workspace_id !== this.workspace ||
        resource.resource_ref.daemon_id !== this.device || resource.resource_ref.local_path !== path ||
        (await directory(path)).path !== selection.path) return false;
    await privateDir(this.root);
    await writePrivateJSON(join(this.root, resource.id + ".json"), {
      ...selection, mode: resource.resource_ref.execution_mode ?? "in_place", workspace: this.workspace, device: this.device, project: resource.project_id, resource: resource.id,
    });
    return true;
  }
  async authorize(data: unknown, target: {workspace:string; device:string; resource:string; project:string; path:string; mode:string}) {
    const live = resourceSchema.parse(data);
    if (target.workspace !== this.workspace || target.device !== this.device ||
      live.id !== target.resource || live.project_id !== target.project || live.workspace_id !== target.workspace ||
      live.resource_ref.local_path !== target.path || live.resource_ref.daemon_id !== target.device ||
      (live.resource_ref.execution_mode || "in_place") !== (target.mode || "in_place")) return false;
    const grant = JSON.parse(await readFile(join(this.root,live.id+".json"),"utf8"));
    const current = await directory(target.path);
    return (grant.mode ?? "in_place") === (target.mode || "in_place") && grant.workspace === target.workspace && grant.device === target.device && grant.resource === target.resource &&
      grant.project === target.project && grant.path === target.path && current.path === target.path;
  }
  async revoke(id: string) {
    await rm(join(this.root, z.string().uuid().parse(id) + ".json"), { force: true });
  }
}

export type FolderIssue = {
  project: string; projectId?: string; resource?: string; checkedAt: number;
  reason: "missing" | "denied" | "unauthorized" | "query";
};

export async function inspectFolders(grants: DirectoryGrants, device: string, workspace: string,
  get: (path: string) => Promise<unknown>) {
  const issues: FolderIssue[] = [];
  let offset = 0;
  for (;;) {
    const page = z.object({
      projects: z.array(z.object({id:z.string().uuid(),title:z.string(),resource_count:z.number().optional()})),
      has_more:z.boolean().optional(),
    }).parse(await get("/projects?workspace_id="+workspace+"&offset="+offset));
    for (const project of page.projects) {
      if (project.resource_count === 0) continue;
      const checkedAt = Date.now();
      try {
        const {resources} = z.object({resources:z.array(z.unknown())}).parse(await get("/projects/"+project.id+"/resources"));
        for (const item of resources) {
          const live = resourceSchema.safeParse(item).data;
          if (!live || live.resource_ref.daemon_id !== device) continue;
          const path = live.resource_ref.local_path;
          const problem = (reason: FolderIssue["reason"]) => issues.push({project:project.title,projectId:project.id,resource:live.id,reason,checkedAt});
          try { await directory(path); }
          catch (error) { problem((error as NodeJS.ErrnoException).code==="ENOENT"?"missing":"denied"); continue; }
          const allowed = await grants.authorize(live,{workspace,device,resource:live.id,project:project.id,path,
            mode:live.resource_ref.execution_mode ?? "in_place"}).catch(() => false);
          if (!allowed) problem("unauthorized");
        }
      } catch { issues.push({project:project.title,projectId:project.id,reason:"query",checkedAt}); }
    }
    if (!page.has_more || !page.projects.length) return issues;
    offset += page.projects.length;
  }
}
