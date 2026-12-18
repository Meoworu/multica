// @vitest-environment node
import { expect, it } from "vitest";
import { mkdir, rename, realpath, readFile, writeFile, symlink } from "node:fs/promises";
import { join } from "node:path";
import { scratch } from "./runtime-fixtures.test-helper";
import { DirectoryGrants, inspectFolders } from "./directory-grants";

it("requires a fresh native choice and accepts same-path replacements but rejects stale workspaces", async () => {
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
  expect(await grant.selected(path)).toBe(true);
  expect(await grant.confirm(path,resource)).toBe(true);
  const file = join(root,resource.id+".json");
  const saved = JSON.parse(await readFile(file,"utf8"));
  expect(saved.file).toBeUndefined();
  await writeFile(file, JSON.stringify({...saved,file:"123:456"}));
  expect(await reopened.authorize(resource,target)).toBe(true);
  await rename(path,path+"-new");
  await symlink(path+"-old",path);
  expect(await reopened.authorize(resource,target)).toBe(false);
  await grant.select(path);
  grant.cancel();
  expect(await grant.confirm(path,resource)).toBe(false);
  await grant.revoke(resource.id);
  await expect(reopened.authorize(resource,target)).rejects.toThrow();
});

it.each(["worktree","in_place"])("checks %s folders without granting access", async mode => {
  const root = await realpath(await scratch());
  const path = join(root,"project");
  const project = "11111111-1111-4111-8111-111111111111";
  const resource = { id:"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", project_id:project, workspace_id:"ws", resource_type:"local_directory",
    resource_ref:{local_path:path,daemon_id:"device",execution_mode:mode} };
  const grants = new DirectoryGrants(root,"ws","device");
  const inspect = () => inspectFolders(grants,"device","ws",async url => url.includes("?")
    ? {projects:[{id:project,title:"Example"}]} : {resources:[resource]});
  expect(await inspect()).toMatchObject([{project:"Example",reason:"missing"}]);
  await mkdir(path);
  expect(await inspect()).toMatchObject([{reason:"unauthorized"}]);
  await grants.select(path);
  await grants.confirm(path,resource);
  expect(await inspect()).toEqual([]);
  await rename(path,path+"-old");
  expect(await inspect()).toMatchObject([{reason:"missing"}]);
  await rename(path+"-old",path);
  expect(await inspect()).toEqual([]);
  await grants.revoke(resource.id);
  expect(await inspect()).toMatchObject([{reason:"unauthorized"}]);
});
