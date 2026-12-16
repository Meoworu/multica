import { execFileSync } from "node:child_process";
import { copyFile } from "node:fs/promises";
import { join, resolve } from "node:path";

const root = resolve(import.meta.dirname, "../../..");
export async function buildLocalCLI(runtime, identity, head, version) {
  if (!/^[a-f0-9]{40}$/.test(head) || !/^[\w.+-]+$/.test(version)) throw new Error("Invalid CLI release");
  const file = join(runtime, "bin/multica");
  const run = (cmd, args) => execFileSync(cmd, args, { cwd: join(root, "server"), encoding: "utf8" }).trim();
  if (run("git", ["rev-parse", "HEAD"]) !== head) throw new Error("CLI source revision mismatch");
  run("go", ["build", "-trimpath", "-ldflags", "-X main.version=" + version + " -X main.commit=" + head,
    "-o", file, "./cmd/multica"]);
  if (!run("/usr/bin/file", ["-b", file]).includes("Mach-O 64-bit executable arm64")) throw new Error("Expected Darwin arm64 CLI");
  run("/usr/bin/codesign", ["--force", "--sign", identity, ...(identity === "-" ? [] : ["--options", "runtime", "--timestamp"]), file]);
  run("/usr/bin/codesign", ["--verify", "--strict", file]);
  const metadata = run("go", ["version", "-m", file]);
  if (!metadata.includes("vcs.revision=" + head)) throw new Error("CLI build revision mismatch");
  const license = "licenses/multica.txt";
  await copyFile(join(root, "LICENSE"), join(runtime, license));
  return { name: "multica", path: "bin/multica", source: "https://github.com/multica-ai/multica/tree/" + head + "/server/cmd/multica", version, license };
}
