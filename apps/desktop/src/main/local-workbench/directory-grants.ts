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

async function identity(path: string) {
  const canonical = await realpath(path);
  await access(canonical, constants.R_OK | constants.W_OK | constants.X_OK);
  const info = await stat(canonical, { bigint: true });
  if (!info.isDirectory()) throw new Error("Not a directory");
  return { path: canonical, file: info.dev + ":" + info.ino };
}

export class DirectoryGrants {
  private choice?: { path: string; file: string };
  constructor(private root: string, private workspace: string, private device: string) {}
  async select(path: string) { this.choice = await identity(path); return this.choice.path; }
  cancel() { this.choice = undefined; }
  async selected(path: string) {
    const choice = this.choice;
    return choice?.path === path && (await identity(path)).file === choice.file && this.choice === choice;
  }
  async confirm(path: string, data: unknown) {
    const selection = this.choice;
    this.cancel();
    const resource = resourceSchema.parse(data);
    if (!selection || selection.path !== path || resource.workspace_id !== this.workspace ||
        resource.resource_ref.daemon_id !== this.device || resource.resource_ref.local_path !== path ||
        (await identity(path)).file !== selection.file) return false;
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
    const current = await identity(target.path);
    return grant.mode === (target.mode || "in_place") && grant.workspace === target.workspace && grant.device === target.device && grant.resource === target.resource &&
      grant.project === target.project && grant.path === target.path && current.path === target.path && current.file === grant.file;
  }
  async revoke(id: string) {
    await rm(join(this.root, z.string().uuid().parse(id) + ".json"), { force: true });
  }
}
