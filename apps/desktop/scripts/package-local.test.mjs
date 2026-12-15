// @vitest-environment node
import { expect, it } from "vitest";
import { readFile } from "node:fs/promises";

import { lock } from "./bundle-local-runtime.mjs";

it("ships pinned tools, licenses and a readable notice without changing the signed release path", async () => {
  const builder = await readFile(import.meta.dirname + "/../electron-builder.local.yml", "utf8");
  expect(builder).toContain('minimumSystemVersion: "' + lock.minimumSystemVersion + '"');
  expect(builder).toContain("notarize: true");
  expect(builder).toMatch(/signIgnore: .*runtime/);
  expect(builder).toContain("path: build/local-readme.txt");
  expect(lock.tools.map(tool => tool.name).sort()).toEqual(["colima", "compose", "docker", "lima"]);
  for (const tool of lock.tools) {
    expect(tool.sha256).toMatch(/^[a-f0-9]{64}$/);
    expect((await readFile(import.meta.dirname + "/../build/local-licenses/" + tool.name + ".txt", "utf8")).length).toBeGreaterThan(500);
  }
  expect(lock.disk.colima).toBe(lock.tools[0].version);
});
