import { readdir, rm } from "node:fs/promises";
import { dirname, join } from "node:path";
import { assertNoBackups, ownedDaemon, finishRemoval, recordRemoval } from "./removal";
import type { LocalManager } from "./manager";

export async function removeInstallation(manager: LocalManager, choice: "keep" | "delete", shutdown?: () => Promise<void>): Promise<void> {
  await manager.stop();
  if (choice === "keep") return shutdown?.();
  if (shutdown) await ownedDaemon(dirname(manager.root));
  await assertNoBackups(manager.root);
  const directories = await readdir(join(manager.root, "instances"), { withFileTypes: true });
  for (const directory of directories) {
    if (!directory.isDirectory() || !/^[a-f0-9]{32}$/.test(directory.name)) throw new Error("Unexpected instance directory; automatic deletion stopped");
    const project = `multica-local-${directory.name}`;
    const containers = (await manager.docker.run(["ps", "--all", "--quiet", "--filter", `label=com.docker.compose.project=${project}`])).split("\n").filter(Boolean);
    if (containers.some((id) => !/^[a-f0-9]{12,64}$/.test(id))) throw new Error("Unexpected container identity; deletion stopped");
    if (containers.length) await manager.docker.run(["rm", "--force", ...containers]);
    const networks = (await manager.docker.run(["network", "ls", "--quiet", "--filter", `label=com.docker.compose.project=${project}`])).split("\n").filter(Boolean);
    if (networks.some((id) => !/^[a-f0-9]{12,64}$/.test(id))) throw new Error("Unexpected network identity; deletion stopped");
    for (const network of networks) await manager.docker.run(["network", "rm", network]);
  }
  if (!shutdown) return rm(manager.root, { recursive: true });
  const base = dirname(manager.root);
  if (manager.root !== join(base, "workbench-colima")) throw new Error("Unexpected installation directory.");
  await shutdown();
  await recordRemoval(base);
  await finishRemoval(base);
}
