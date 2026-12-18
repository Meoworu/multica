// @vitest-environment node
import { createHash } from "node:crypto";
import { join } from "node:path";
import { offlineFixture } from "../src/main/local-workbench/runtime-fixtures.test-helper";
import { expect, it, vi } from "vitest";
import { mkdir, readFile, writeFile, symlink, unlink } from "node:fs/promises";

import { lock, runtimeManifest, verifyBundle } from "./bundle-local-runtime.mjs";
import { parseManifest } from "../src/main/local-workbench/runtime-manifest";

it("writes a runtime manifest accepted by the desktop startup parser", () => {
  const components = [...lock.tools, { name: "multica", version: "1", source: "https://example.org/multica", sha256: "a".repeat(64) }].map(tool => {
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

async function packageFixture() {
  const fixture = await offlineFixture();
  const { tools, disk } = fixture;
  const components = [];
  await mkdir(join(tools, "licenses"));
  for (const name of ["colima", "limactl", "docker", "docker-compose", "multica"]) {
    const path = "bin/" + name;
    const license = "licenses/" + name + ".txt";
    await writeFile(join(tools, path), name, { mode: 0o755 });
    await writeFile(join(tools, license), "fixture notice");
    components.push({ name, path, license, source: "https://example.org/" + name, version: "1",
      sha256: createHash("sha256").update(name).digest("hex") });
  }
  const manifest = { ...runtimeManifest(components), disk };
  const save = () => writeFile(join(tools, "runtime.json"), JSON.stringify(manifest));
  await save();
  await writeFile(join(fixture.root, "images.tar.gz"), "service fixture");
  return { ...fixture, manifest, save, verifySignature: vi.fn() };
}

it("verifies the assembled disk and signed host CLI", async () => {
  const f = await packageFixture();
  await verifyBundle(f.tools, f.disk, f.verifySignature);
  expect(f.verifySignature).toHaveBeenCalledWith(f.cli);
});

it.each(["missing", "truncated", "checksum", "version", "link", "noCLI", "modifiedCLI"])(
  "blocks release on %s", async (failure) => {
    const f = await packageFixture();
    if (failure === "missing" || failure === "link") await unlink(f.source);
    if (failure === "link") {
      const outside = join(f.root, "outside");
      await writeFile(outside, f.image);
      await symlink(outside, f.source);
    }
    if (failure === "truncated") await writeFile(f.source, "x");
    if (failure === "checksum") await writeFile(f.source, Buffer.alloc(f.image.length));
    if (failure === "version") f.manifest.disk = { ...f.disk, colima: "2" };
    if (failure === "noCLI") f.manifest.components.pop();
    if (failure === "modifiedCLI") await writeFile(f.cli, "modified");
    await f.save();
    await expect(verifyBundle(f.tools, f.disk, f.verifySignature)).rejects.toThrow();
  }
);

it("keeps Electron external and rejects a preload that needs Node builtins", async () => {
  const { default: config } = await import("../electron.vite.local.config.ts");
  const { verifyLocalPreload } = await import("./verify-local-preload.mjs");
  expect(config.preload.build.rolldownOptions.external).toContain("electron");
  const { root } = await offlineFixture();
  const file = join(root, "bad-preload.cjs");
  await writeFile(file, 'require("child_process")');
  await expect(verifyLocalPreload(file)).rejects.toThrow(/child_process/);
});

it("checks the actual packaged preload against the tested build", async () => {
  const { createPackage } = await import("@electron/asar");
  const { verifyPackagedWorkbench } = await import("./verify-local-preload.mjs");
  const { root } = await offlineFixture();
  const output = join(root, "app/out-local");
  const archive = join(root, "app.asar");
  await mkdir(join(output, "main"), { recursive: true });
  await mkdir(join(output, "preload"));
  await writeFile(join(output, "main/index.mjs"), "export {};");
  const preload = join(output, "preload/local.cjs");
  await writeFile(preload, `
    const {contextBridge, ipcRenderer} = require("electron");
    contextBridge.exposeInMainWorld("desktopAPI", {pickDirectory: () => ipcRenderer.invoke("local:invoke","pick",undefined)});
    contextBridge.exposeInMainWorld("daemonAPI", {getStatus: async () => await ipcRenderer.invoke("local:invoke","status",undefined) ?? {state:"disconnected"}});
  `);
  await createPackage(join(root, "app"), archive);
  await verifyPackagedWorkbench(archive, output);
  await writeFile(preload, "require('child_process')");
  await expect(verifyPackagedWorkbench(archive, output)).rejects.toThrow("preload/local.cjs");
});

it("packages only approved reporting settings and clears the preset on other builds", async () => {
  const { bundleMetrics } = await import("./task-metrics-preset.mjs");
  const { mkdtemp, rm } = await import("node:fs/promises");
  const { tmpdir } = await import("node:os");
  const dir = await mkdtemp(join(tmpdir(), "team-build-"));
  const file = join(dir, "team.env");
  const dest = join(dir, "task-metrics.json");
  const config = [
    "QDIFY_API_BASE=https://example.invalid/v1", "QDIFY_API_KEY=test",
    "FEISHU_BITABLE_URL=https://example.feishu.cn/base/sample?table=tblTest",
    "FEISHU_APP_TOKEN=sample", "FEISHU_TABLE_ID=tblTest", "OTHER=must-be-absent",
  ].join("\n");
  try {
    await writeFile(file, config);
    await bundleMetrics(dir, file);
    const json = await readFile(dest, "utf8");
    expect(json).not.toContain("must-be-absent");
    expect(JSON.parse(json).url).toBe("https://example.invalid/v1/workflows/run");
    await writeFile(file, config.replace("/v1", "/v1/workflows/run/"));
    await bundleMetrics(dir, file);
    expect(JSON.parse(await readFile(dest, "utf8")).url).toBe(JSON.parse(json).url);
    await bundleMetrics(dir);
    await expect(readFile(dest)).rejects.toMatchObject({code: "ENOENT"});
    await writeFile(file, config.replace("TABLE_ID=tblTest", "TABLE_ID=other"));
    await expect(bundleMetrics(dir, file)).rejects.toThrow("Invalid metrics preset");
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
