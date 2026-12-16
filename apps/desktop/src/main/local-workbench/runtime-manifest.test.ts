// @vitest-environment node
import { expect, it } from "vitest";
import { parseManifest, checkFile } from "./runtime-manifest";
import { scratch } from "./runtime-fixtures.test-helper";
import { symlink, writeFile } from "node:fs/promises";
import { join } from "node:path";

const components = ["colima", "limactl", "docker", "docker-compose", "multica"].map(name => ({
  name, version: "1", path: "bin/" + name, source: "https://example.org/tool", license: "licenses/tool", sha256: "a".repeat(64),
}));
const manifest = {
  schema: 1, architecture: "arm64", minimumSystemVersion: "13.0.0", components,
  disk: { colima: "1", url: "https://github.com/abiosoft/colima-core/releases/download/v1/image.raw.gz", bytes: 123, sha512: "b".repeat(128) }
};
it("checks minimum OS and all required tools", () => {
  expect(parseManifest(manifest, "13.0").disk.bytes).toBe(123);
  expect(() => parseManifest(manifest, "12.9")).toThrow();
  for (const patch of [{ schema: 2 }, { architecture: "x64" }, { minimumSystemVersion: null }, { minimumSystemVersion: "13.x" }, { components: [] }, { components: [...components, components[0]] }])
    expect(() => parseManifest({ ...manifest, ...patch }, "14.0")).toThrow();
});
it("rejects escaping paths, links and modified content", async () => {
  const root = await scratch();
  await writeFile(join(root, "bad"), "modified");
  await symlink("..", join(root, "escape"));
  for (const file of ["bad", "../bad", "/tmp", "escape"]) await expect(checkFile(root, file, "a".repeat(64))).rejects.toThrow();
});
