// @vitest-environment node
import { expect, it, vi } from "vitest";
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
  expect(runtimeArgs("mc", "/data", "disk", true)).toEqual(expect.arrayContaining(["--dns-host","lima-colima-mc=127.0.1.1","--activate=false", "--cpu", "2", "--disk", "30", "--memory", "4", "/data:w"]));
  expect(runtimeArgs("mc", "/data", "disk", false)).not.toContain("--disk");
  expect(() => runtimeArgs("mc", "/data,~", "disk", true)).toThrow();
  expect(() => profileState('{"name":"other","status":"Running"}', "mc")).toThrow();
  expect(() => profileState('{"name":"mc","status":"Unknown"}', "mc")).toThrow();
});

it("only prepares a disk when creating a machine", async () => {
  const { startMachine } = await import("./runtime");
  const calls: string[] = [];
  for (const state of ["Running", "Stopped", "absent"] as const) {
    await startMachine(state, async () => { calls.push("prepare"); return "disk"; },
      async disk => { calls.push(disk ?? "reuse"); }, new AbortController().signal);
  }
  expect(calls).toEqual(["reuse", "prepare", "disk"]);
  expect(runtimeArgs("mc", "/data", undefined, false)).not.toContain("--disk-image");
});

it("starts the VM deadline after disk preparation", async () => {
  const { startMachine } = await import("./runtime");
  const deadline = vi.spyOn(AbortSignal, "timeout");
  try {
    await startMachine("absent", async () => {
      expect(deadline).not.toHaveBeenCalled();
      return "disk";
    }, async () => { expect(deadline).toHaveBeenCalledWith(120_000); }, new AbortController().signal);
  } finally { deadline.mockRestore(); }
});
