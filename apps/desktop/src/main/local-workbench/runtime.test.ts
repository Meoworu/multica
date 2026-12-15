// @vitest-environment node
import { expect, it } from "vitest";
import { scratch } from "./runtime-fixtures.test-helper";
import { installation } from "./installation";
import { runtimeArgs, runtimeEnv, profileState } from "./runtime";
import { join } from "node:path";
import { mkdir, unlink } from "node:fs/promises";
it("reuses ownership and refuses orphaned instances", async () => {
  const base = await scratch();
  const first = await installation(base);
  expect((await installation(base)).id).toBe(first.id);
  await mkdir(join(base, "workbench-colima", "instances", "orphan"), { recursive: true });
  await unlink(join(base, "runtime", "owner.json"));
  await expect(installation(base)).rejects.toThrow();
});
it("isolates engine, mounts and initial allocations", () => {
  expect(runtimeEnv("/private/test", "/bundle")).not.toHaveProperty("DOCKER_HOST");
  expect(runtimeArgs("mc", "/data", "disk", true)).toEqual(expect.arrayContaining(["--activate=false", "--cpu", "2", "--disk", "30", "--memory", "4", "/data:w"]));
  expect(runtimeArgs("mc", "/data", "disk", false)).not.toContain("--disk");
  expect(() => runtimeArgs("mc", "/data,~", "disk", true)).toThrow();
  expect(() => profileState('{"name":"other","status":"Running"}', "mc")).toThrow();
  expect(() => profileState('{"name":"mc","status":"Unknown"}', "mc")).toThrow();
});
