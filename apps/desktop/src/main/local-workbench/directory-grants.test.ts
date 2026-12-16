// @vitest-environment node
import { expect, it } from "vitest";
import { mkdir, rename, realpath } from "node:fs/promises";
import { join } from "node:path";
import { scratch } from "./runtime-fixtures.test-helper";
import { DirectoryGrants } from "./directory-grants";

it("requires a fresh native choice and rejects replaced directories and stale workspaces", async () => {
  const root = await realpath(await scratch());
  const path = join(root,"project");
  await mkdir(path);
  const grant = new DirectoryGrants(root,"ws","device");
  const resource = { id:"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", project_id:"project", workspace_id:"ws", resource_type:"local_directory",
    resource_ref:{ local_path:path, daemon_id:"device", execution_mode:"in_place" } };
  expect(await grant.confirm(path,resource)).toBe(false);
  await grant.select(path);
  expect(await grant.confirm(path,{...resource,workspace_id:"other"})).toBe(false);
  await grant.select(path);
  expect(await grant.confirm(path,resource)).toBe(true);
  expect(await grant.confirm(path,resource)).toBe(false);
  const target = {path, device:"device",workspace:"ws",resource:resource.id,project:"project",mode:"in_place"};
  const reopened = new DirectoryGrants(root,"ws","device");
  expect(await reopened.authorize(resource,target)).toBe(true);
  expect(await reopened.authorize(resource,{...target,mode:"worktree"})).toBe(false);
  const changed = { ...resource, resource_ref: { ...resource.resource_ref, execution_mode: "worktree" } };
  expect(await reopened.authorize(changed, { ...target, mode: "worktree" })).toBe(false);
  await grant.select(path);
  await rename(path,path+"-old");
  await mkdir(path);
  expect(await grant.confirm(path,resource)).toBe(false);
  expect(await reopened.authorize(resource,target)).toBe(false);
  await grant.select(path);
  grant.cancel();
  expect(await grant.confirm(path,resource)).toBe(false);
  await grant.revoke(resource.id);
  await expect(reopened.authorize(resource,target)).rejects.toThrow();
});
