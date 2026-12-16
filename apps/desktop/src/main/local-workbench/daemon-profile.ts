import { randomUUID } from "node:crypto";
import { readFile, readdir, writeFile } from "node:fs/promises";
import { homedir, hostname } from "node:os";
import { join } from "node:path";
import { privateDir, exists } from "./installation";
import { writePrivateJSON } from "./config";

export async function localProfile(base: string, installationId: string) {
  if (!/^[a-f0-9]{16}$/.test(installationId)) throw new Error("Missing installation identity");
  const root = join(base, "daemon");
  await privateDir(root);
  const marker = join(root, "owner.json");
  if (!await exists(marker)) {
    if ((await readdir(root)).length) throw new Error("Unknown daemon ownership");
    await writePrivateJSON(marker, { installationId, daemonId: randomUUID() });
  }
  const owner = JSON.parse(await readFile(marker, "utf8"));
  if (owner?.installationId !== installationId || typeof owner.daemonId !== "string" ||
      !/^[a-f0-9-]{36}$/.test(owner.daemonId)) throw new Error("Unknown daemon ownership");
  const daemonId: string = owner.daemonId;
  const name = "local-" + installationId;
  const dir = join(root, "profiles", name);
  const workspaces = join(root, "workspaces");
  await privateDir(join(root, "profiles"));
  await privateDir(dir);
  await privateDir(workspaces);
  const identity = join(root, "daemon.id");
  if (!await exists(identity)) await writeFile(identity, daemonId, { flag: "wx", mode: 0o600 });
  if ((await readFile(identity, "utf8")).trim() !== daemonId) throw new Error("Daemon identity changed");
  const home = homedir();
  const nvm = join(home, ".nvm/versions/node");
  const versions = (await readdir(nvm).catch(() => [] as string[])).filter(v => /^v\d+\.\d+\.\d+$/.test(v))
    .sort((a,b) => b.localeCompare(a, "en", { numeric: true }));
  const bins = [join(home, ".local/bin"), "/opt/homebrew/bin", "/usr/local/bin",
    join(home, ".volta/bin"), join(home, ".npm-global/bin"), ...versions.map(v => join(nvm, v, "bin"))];
  const env: NodeJS.ProcessEnv = {
    HOME: home, USER: process.env.USER, TMPDIR: process.env.TMPDIR, LANG: "en_US.UTF-8",
    PATH: [...bins, "/usr/bin", "/bin", "/usr/sbin", "/sbin"].join(":"),
    MULTICA_WORKBENCH_CONTROL: "1", MULTICA_WORKBENCH_BIN: bins.join(":"),
    MULTICA_WORKBENCH_ROOT: root, MULTICA_DAEMON_ID: daemonId,
  };
  return { name, root, dir, workspaces, env, daemonId, deviceName: hostname() };
}
export type LocalProfile = Awaited<ReturnType<typeof localProfile>>;
