import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { createReadStream } from "node:fs";
import { buildLocalCLI } from "./build-local-cli.mjs";
import { parseManifest, checkFile } from "../src/main/local-workbench/runtime-manifest.ts";
import { lstat, chmod, copyFile, mkdir, mkdtemp, readFile, readdir, rename, rm, writeFile } from "node:fs/promises";
import { basename, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { tmpdir } from "node:os";
import { isDeepStrictEqual } from "node:util";

const desktop = resolve(import.meta.dirname, "..");
export const lock = JSON.parse(await readFile(join(desktop, "build/local-runtime.lock.json"), "utf8"));
const run = (cmd, args) => execFileSync(cmd, args, { encoding: "utf8" }).trim();

async function hash(path, algorithm = "sha256") {
  const digest = createHash(algorithm);
  for await (const chunk of createReadStream(path)) digest.update(chunk);
  return digest.digest("hex");
}

async function fetchVerified(url, path, digest, algorithm, name) {
  const cache = process.env.MULTICA_LOCAL_BUILD_CACHE;
  if (cache) {
    const source = join(cache, name);
    if (!(await lstat(source)).isFile()) throw new Error("Invalid build input: " + name);
    await copyFile(source, path);
  } else run("/usr/bin/curl", ["--fail", "--location", "--proto", "=https", "--proto-redir", "=https",
    "--silent", "--show-error", "--retry", "2", "--speed-limit", "1", "--speed-time", "60", "--output", path, url]);
  if (await hash(path, algorithm) !== digest) throw new Error("Checksum mismatch for " + basename(path));
}

export function runtimeManifest(components) {
  const { schema, architecture, minimumSystemVersion, disk } = lock;
  return { schema, architecture, minimumSystemVersion, disk, components };
}

export async function bundleRuntime(resources, identity = "-", head = run("git", ["rev-parse", "HEAD"]), version = "preflight") {
  const temporary = await mkdtemp(join(tmpdir(), "multica-tools-"));
  const root = join(resources, "runtime");
  const bin = join(root, "bin");
  const components = [];
  try {
    await rm(root, { recursive: true, force: true });
    await mkdir(bin, { recursive: true });
    await mkdir(join(root, "licenses"));
    for (const tool of lock.tools) {
      const file = join(temporary, basename(tool.source));
      await fetchVerified(tool.source, file, tool.sha256, "sha256", tool.name);
      if (tool.name === "lima") run("/usr/bin/tar", ["-xzf", file, "-C", root]);
      else if (tool.name === "docker") run("/usr/bin/tar", ["-xzf", file, "-C", bin, "--strip-components", "1", "docker/docker"]);
      else await copyFile(file, join(bin, tool.name === "compose" ? "docker-compose" : "colima"));
      await copyFile(join(desktop, "build/local-licenses", tool.name + ".txt"), join(root, "licenses", tool.name + ".txt"));
    }
    const entitlements = join(temporary, "vz.plist");
    await writeFile(entitlements, '<plist version="1.0"><dict><key>com.apple.security.virtualization</key><true/></dict></plist>');
    for (const entry of await readdir(root, { recursive: true, withFileTypes: true })) {
      if (!entry.isFile()) continue;
      const file = join(entry.parentPath, entry.name);
      const path = relative(root, file);
      if (path.startsWith("licenses/")) continue;
      const binary = path.startsWith("bin/");
      const key = binary && ["colima", "docker", "docker-compose"].includes(entry.name) ? entry.name.replace("docker-compose", "compose") : "lima";
      const tool = lock.tools.find(t => t.name === key);
      if (binary) await chmod(file, 0o755);
      if (run("/usr/bin/file", ["-b", file]).includes("Mach-O")) {
        const vz = ["limactl", "lima-driver-vz"].includes(entry.name);
        run("/usr/bin/codesign", ["--force", "--sign", identity, ...(identity === "-" ? [] : ["--options", "runtime", "--timestamp"]),
          ...(vz ? ["--entitlements", entitlements] : []), file]);
      }
      components.push({
        name: binary ? entry.name : path, path, version: tool.version, source: tool.source,
        license: "licenses/" + key + ".txt", sha256: await hash(file)
      });
    }
    const cli = await buildLocalCLI(root, identity, head, version);
    components.push({ ...cli, sha256: await hash(join(root, cli.path)) });
    const target = join(root, "disk.raw.gz");
    const part = target + ".part";
    try {
      await fetchVerified(lock.disk.url, part, lock.disk.sha512, "sha512", "disk.raw.gz");
      if ((await lstat(part)).size !== lock.disk.bytes) throw new Error("Wrong disk size");
      await rename(part, target);
    } finally { await rm(part, { force: true }); }
    await writeFile(join(root, "runtime.json.part"), JSON.stringify(runtimeManifest(components), null, 2));
    await rename(join(root, "runtime.json.part"), join(root, "runtime.json"));
    await verifyBundle(root);
  } finally { await rm(temporary, { recursive: true, force: true }); }
}

function verifySignature(file) {
  const name = basename(file);
  const format = run("/usr/bin/file", ["-b", file]);
  if (["colima", "limactl", "docker", "docker-compose", "multica"].includes(name) &&
      !format.includes("arm64")) throw new Error("Invalid architecture for " + name);
  if (!format.includes("Mach-O")) return;
  run("/usr/bin/codesign", ["--verify", "--strict", file]);
  if (["limactl", "lima-driver-vz"].includes(name) &&
      !run("/usr/bin/codesign", ["-d", "--entitlements", ":-", file]).includes("com.apple.security.virtualization")) {
    throw new Error("Missing virtualization entitlement");
  }
}

export async function verifyBundle(root, expected = lock.disk, verify = verifySignature) {
  const raw = JSON.parse(await readFile(join(root, "runtime.json"), "utf8"));
  const { components, disk } = parseManifest(raw, lock.minimumSystemVersion);
  if (!isDeepStrictEqual(raw.disk, expected)) throw new Error("Missing or mismatched runtime disk metadata");
  const image = join(root, "disk.raw.gz");
  const info = await lstat(image);
  if (!info.isFile() || info.size !== disk.bytes || await hash(image, "sha512") !== disk.sha512)
    throw new Error("Invalid bundled disk image");
  for (const c of components) {
    await checkFile(root, c.path, c.sha256);
    await checkFile(root, c.license);
    const file = join(root, c.path);
    if (c.path.startsWith("bin/") && !((await lstat(file)).mode & 0o111)) throw new Error("Not executable: " + c.name);
    verify(file);
  }
  return components.find(c => c.name === "multica");
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  if (process.platform !== "darwin" || process.arch !== "arm64" || !process.argv.includes("--preflight")) throw new Error("Use --preflight on Apple silicon");
  const resources = join(desktop, "resources/local");
  await bundleRuntime(resources);
}
