// @vitest-environment node
import { expect, it, vi } from "vitest";
import { mkdir, stat } from "node:fs/promises";
import { join } from "node:path";
import { scratch } from "./runtime-fixtures.test-helper";
import { LocalManager } from "./manager";
import { LocalDocker } from "./docker";
import { newInstance } from "./config";
import { removeInstallation } from "./uninstall";

it("keeps local data until the dedicated machine is removed", async () => {
  const base = await scratch();
  const root = join(base, "workbench-colima");
  await mkdir(join(base, "runtime"));
  const manager = new LocalManager(new LocalDocker("/missing", "fixture"), root, "/missing", newInstance({
    schema: 1, postgresMajor: 17, architecture: "arm64", head: "a".repeat(40), upstream: "b".repeat(40), patches: [], migration: 1, version: "1",
    images: { postgres: "sha256:" + "a".repeat(64), frontend: "sha256:" + "b".repeat(64), backend: "sha256:" + "c".repeat(64) },
  }));
  vi.spyOn(manager, "stop").mockResolvedValue();
  const legacy = join(base, "old");
  await mkdir(legacy);
  await mkdir(join(root, "instances"), { recursive: true });
  const shutdown = vi.fn().mockRejectedValueOnce(new Error("stop failed")).mockResolvedValue(undefined);
  await expect(removeInstallation(manager, "delete", shutdown)).rejects.toThrow("stop failed");
  expect((await stat(root)).isDirectory()).toBe(true);
  await removeInstallation(manager, "delete", shutdown);
  await expect(stat(root)).rejects.toMatchObject({ code: "ENOENT" });
  expect((await stat(legacy)).isDirectory()).toBe(true);
});

it("resumes a confirmed deletion after interruption without recreating the machine", async () => {
  const { recordRemoval, finishRemoval, pendingRemoval } = await import("./removal");
  const base = await scratch();
  const data = join(base, "workbench-colima");
  const runtime = join(base, "runtime");
  await mkdir(data);
  await mkdir(runtime);
  await recordRemoval(base);
  const { rm } = await import("node:fs/promises");
  await rm(runtime, { recursive: true });
  expect(await pendingRemoval(base)).toBe(true);
  await finishRemoval(base);
  expect(await pendingRemoval(base)).toBe(false);
  await expect(stat(data)).rejects.toMatchObject({code:"ENOENT"});
});

it("blocks deletion of a directory containing a saved backup or a replacement directory", async () => {
  const { assertNoBackups, recordRemoval, finishRemoval } = await import("./removal");
  const { rename } = await import("node:fs/promises");
  const base = await scratch();
  const data = join(base, "workbench-colima");
  await mkdir(data);
  await mkdir(join(base, "runtime"));
  await recordRemoval(base);
  await mkdir(join(data,"archive.multicabackup"));
  await expect(assertNoBackups(data)).rejects.toThrow("backup");
  await expect(finishRemoval(base)).rejects.toThrow("backup");
  await rename(data,join(base,"retained"));
  await mkdir(data);
  await expect(finishRemoval(base)).rejects.toThrow("changed");
  expect((await stat(data)).isDirectory()).toBe(true);
});

it("only deletes the owned profile and preserves external folders", async () => {
  const { installation } = await import("./installation");
  const { localProfile } = await import("./daemon-profile");
  const { recordRemoval, finishRemoval } = await import("./removal");
  const base = await scratch();
  const project = join(base,"external");
  await mkdir(project);
  const {id} = await installation(base);
  const profile = await localProfile(base,id);
  await recordRemoval(base);
  await finishRemoval(base);
  expect((await stat(project)).isDirectory()).toBe(true);
  await expect(stat(profile.root)).rejects.toMatchObject({code:"ENOENT"});
});
