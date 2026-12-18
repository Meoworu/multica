#!/usr/bin/env node
import { bundleMetrics } from "./task-metrics-preset.mjs";
import { verifyLocalPreload, verifyPackagedWorkbench } from "./verify-local-preload.mjs";
import { bundleRuntime, verifyBundle, lock } from "./bundle-local-runtime.mjs";
import { execFileSync, spawn } from "node:child_process";
import { tmpdir } from "node:os";
import { createReadStream, createWriteStream } from "node:fs";
import { copyFile, mkdtemp, rmdir, stat, mkdir, readFile, readdir, writeFile } from "node:fs/promises";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { createGzip } from "node:zlib";
import { pipeline } from "node:stream/promises";
import { once } from "node:events";
import { createHash } from "node:crypto";

const desktop = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const root = resolve(desktop, "../..");
const resources = resolve(desktop, "resources/local");
const smoke = process.argv.includes("--smoke");
const resourcesOnly = process.argv.includes("--resources-only");
function run(command, args, cwd = root) {
  return execFileSync(command, args, { cwd, encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] }).trim();
}
function buildStep(args) {
  execFileSync("pnpm", args, { cwd: desktop, stdio: "inherit" });
}
if (process.platform !== "darwin" || process.arch !== "arm64") throw new Error("Build the local edition on an Apple silicon Mac");
const head = run("git", ["rev-parse", "HEAD"]);
const upstream = "02ca98ad7d42814f01e632afb1bc457109caf689";
const patches = run("git", ["rev-list", "--reverse", `${upstream}..${head}`]).split("\n").filter(Boolean);
function verifySource() {
  if (run("git", ["rev-parse", "HEAD"]) !== head || run("git", ["status", "--porcelain"])) throw new Error("Source changed during packaging; commit changes and rebuild");
}
verifySource();
if (!smoke && !resourcesOnly && !run("security", ["find-identity", "-v", "-p", "codesigning"]).includes("Developer ID Application:")) {
  throw new Error("A valid Developer ID Application signing identity is required. Configure organization signing and notarization, or use --smoke for local verification.");
}
const identity = smoke || resourcesOnly ? "-" : run("security", ["find-identity", "-v", "-p", "codesigning"]).match(/"((?:Developer ID Application: )[^"]+)"/)?.[1];
if (!identity) throw new Error("Missing signing identity");
const context = run("docker", ["context", "show"]);
if (process.env.DOCKER_HOST && !process.env.DOCKER_HOST.startsWith("unix://")) throw new Error("Remote Docker is not supported");
const endpoint = JSON.parse(run("docker", ["context", "inspect", context, "--format", "{{json .Endpoints.docker.Host}}"]));
if (!endpoint.startsWith("unix://")) throw new Error("Remote Docker is not supported");
const docker = (args) => run("docker", ["--context", context, ...args]);
await mkdir(resources, { recursive: true });
const version = `${JSON.parse(await readFile(resolve(desktop, "package.json"), "utf8")).version}-local.${patches.length}`;
await bundleRuntime(resources, identity, head, version);
await bundleMetrics(resources, process.env.MULTICA_TEAM_METRICS_FILE);
const tags = { backend: `multica-local-backend:${head}`, frontend: `multica-local-web:${head}`, postgres: lock.postgres };
docker(["build", "--platform", "linux/arm64", "--build-arg", `VERSION=${version}`, "--build-arg", `COMMIT=${head}`, "--tag", tags.backend, "--file", "Dockerfile", "."]);
docker(["build", "--platform", "linux/arm64", "--build-arg", `NEXT_PUBLIC_APP_VERSION=${version}`, "--build-arg", "NEXT_PUBLIC_LOCAL_WORKBENCH=1", "--tag", tags.frontend, "--file", "Dockerfile.web", "."]);
docker(["pull", "--platform", "linux/arm64", tags.postgres]);
const images = Object.fromEntries(Object.entries(tags).map(([key, tag]) => [key, docker(["image", "inspect", "--format", "{{.Id}}", tag])]));
if (Object.values(images).some((image) => !/^sha256:[a-f0-9]{64}$/.test(image))) throw new Error("Release image IDs are invalid");
const migration = Math.max(...(await readdir(resolve(root, "server/migrations"))).filter((name) => /^\d+_.*\.up\.sql$/.test(name)).map((name) => Number(name.split("_")[0])));
verifySource();
await writeFile(resolve(resources, "release.json"), JSON.stringify({ schema: 1, daemonProtocol: 1, resourceProtocol: 1, version, head, upstream, patches, migration, postgresMajor: 17, architecture: "arm64", images }, null, 2));
const licenses = JSON.parse(run("pnpm", ["licenses", "list", "--json"]));
const dependencies = [];
await mkdir(resolve(resources, "licenses"), { recursive: true });
for (const [license, packages] of Object.entries(licenses)) {
  if (!Array.isArray(packages)) continue;
  for (const entry of packages) {
    const notices = new Set();
    for (const path of entry.paths ?? []) {
      const source = resolve(root, path);
      let files;
      try { files = await readdir(source, { withFileTypes: true }); } catch { continue; }
      for (const file of files) {
        if (!file.isFile() || !/^(licen[sc]e|notice|copyright)([._-].*)?$/i.test(file.name)) continue;
        const content = await readFile(resolve(source, file.name));
        const digest = createHash("sha256").update(content).digest("hex");
        await writeFile(resolve(resources, "licenses", `${digest}.txt`), content);
        notices.add(`licenses/${digest}.txt`);
      }
    }
    dependencies.push({ name: entry.name, versions: entry.versions, license, notices: [...notices] });
  }
}
await writeFile(resolve(resources, "third-party-inventory.json"), JSON.stringify({ scope: "source workspace dependency inventory; includes packages beyond the shipped local app", dependencies }, null, 2));
await copyFile(resolve(root, "deploy/local/compose.yml"), resolve(resources, "compose.yml"));
const saved = spawn("docker", ["--context", context, "image", "save", ...Object.values(tags)], { cwd: root, stdio: ["ignore", "pipe", "inherit"] });
const completed = once(saved, "close");
await pipeline(saved.stdout, createGzip(), createWriteStream(resolve(resources, "images.tar.gz")));
if ((await completed)[0] !== 0) throw new Error("Bundling local images failed");
if (!resourcesOnly) {
  verifySource();
  buildStep(["exec", "electron-vite", "build", "--config", "electron.vite.local.config.ts"]);
  await verifyLocalPreload(resolve(desktop, "out-local/preload/local.cjs"));
  const overrides = smoke ? ["-c.mac.identity=-", "-c.mac.notarize=false"] : [];
  buildStep(["exec", "electron-builder", "--config", "electron-builder.local.yml", `-c.extraMetadata.version=${version}`, "--mac", "--arm64", "--publish", "never", ...overrides]);
  async function checkApp(app) {
    run("codesign", ["--verify", "--deep", "--strict", app]);
    await verifyPackagedWorkbench(resolve(app, "Contents/Resources/app.asar"), resolve(desktop, "out-local"));
    const local = resolve(app, "Contents/Resources/local");
    const cli = await verifyBundle(resolve(local, "runtime"));
    if (cli.version !== version || !cli.source.endsWith("/" + head + "/server/cmd/multica"))
      throw new Error("Host CLI does not match the service release");
    for (const name of ["images.tar.gz", "release.json", "compose.yml", "runtime/runtime.json"]) {
      const digest = async (path) => {
        const hash = createHash("sha256");
        for await (const chunk of createReadStream(path)) hash.update(chunk);
        return hash.digest("hex");
      };
      if (await digest(resolve(local, name)) !== await digest(resolve(resources, name)))
        throw new Error("Packaged resource mismatch: " + name);
    }
  }
  await checkApp(resolve(desktop, "dist/local/mac-arm64/Multica Local.app"));
  const dmg = resolve(desktop, `dist/local/multica-local-${version}-mac-arm64.dmg`);
  run("hdiutil", ["verify", dmg]);
  const volume = await mkdtemp(resolve(tmpdir(), "multica-verify-"));
  let mounted = false;
  try {
    run("hdiutil", ["attach", "-readonly", "-nobrowse", "-mountpoint", volume, dmg]);
    mounted = true;
    await checkApp(resolve(volume, "Multica Local.app"));
    const notice = await readFile(resolve(volume, "local-readme.txt"));
    if (!notice.equals(await readFile(resolve(desktop, "build/local-readme.txt"))))
      throw new Error("Incorrect installation instructions");
    console.log("Verified DMG size in bytes:", (await stat(dmg)).size);
  } finally {
    if (mounted) run("hdiutil", ["detach", volume]);
    await rmdir(volume);
  }
  if (!smoke) {
    run("xcrun", ["stapler", "validate", resolve(desktop, `dist/local/multica-local-${version}-mac-arm64.dmg`)]);
    run("spctl", ["--assess", "--type", "execute", resolve(desktop, "dist/local/mac-arm64/Multica Local.app")]);
  }
}
verifySource();
console.log(`Local release ${head} prepared${smoke ? " (ad-hoc signed smoke build; not distribution acceptance)" : ""}`);
