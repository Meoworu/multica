// @vitest-environment node
import { expect, it } from "vitest";
import { readFile } from "node:fs/promises";

import { lock, runtimeManifest } from "./bundle-local-runtime.mjs";
import { parseManifest } from "../src/main/local-workbench/runtime-manifest";

it("writes a runtime manifest accepted by the desktop startup parser", () => {
  const components = lock.tools.map(tool => {
    const name = ({ lima: "limactl", compose: "docker-compose" })[tool.name] ?? tool.name;
    return { ...tool, name, path: "bin/" + name, license: "licenses/" + tool.name + ".txt" };
  });
  const manifest = JSON.parse(JSON.stringify(runtimeManifest(components)));
  expect(parseManifest(manifest, lock.minimumSystemVersion).disk).toEqual(lock.disk);
});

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
