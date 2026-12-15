import { readdir, rm } from "node:fs/promises";
import { join } from "node:path";
import type { LocalManager } from "./manager";

export async function removeInstallation(manager: LocalManager, choice: "keep" | "delete"): Promise<void> {
  await manager.stop();
  if (choice === "keep") return;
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
  await rm(manager.root, { recursive: true });
}
