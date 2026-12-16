import { createHash } from "node:crypto";
import { mkdtemp, rm, mkdir, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach } from "vitest";

export async function scratch() {
  const path = await mkdtemp(join(tmpdir(), "local test-"));
  afterEachCleanup.add(path);
  return path;
}
const afterEachCleanup = new Set<string>();
afterEach(async () => {
  for (const path of afterEachCleanup) await rm(path, { recursive: true, force: true });
  afterEachCleanup.clear();
});

export async function offlineFixture(options: { cached?: boolean; partial?: boolean } = {}) {
  const root = await scratch();
  const tools = join(root, "bundle");
  const dir = join(root, "runtime");
  const bin = join(tools, "bin");
  await mkdir(bin, { recursive: true });
  await mkdir(dir, { mode: 0o700 });
  const image = Buffer.from("fixture disk");
  const disk = {
    bytes: image.length, sha512: createHash("sha512").update(image).digest("hex"),
    url: "https://github.com/abiosoft/colima-core/releases/download/v1/test.raw.gz", colima: "1",
  };
  const source = join(tools, "disk.raw.gz");
  const target = join(dir, disk.sha512 + ".raw.gz");
  await writeFile(source, image);
  if (options.cached) await writeFile(target, image);
  if (options.partial) await writeFile(target + ".part", "incomplete");
  const cli = join(bin, "multica");
  await writeFile(cli, "#!/bin/sh\nexit 1\n", { mode: 0o700 });
  return { root, dir, tools, image, disk, source, target, cli, env: { HOME: root, PATH: bin } };
}
