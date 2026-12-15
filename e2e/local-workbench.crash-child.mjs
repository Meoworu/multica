// Explicit opt-in child: exit after real staged health without lifecycle cleanup.
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

if (process.env.MULTICA_RUN_LOCAL_WORKBENCH_TEST !== "1") throw new Error("Runtime fixture opt-in required");
const [bundle, data, resources, archive, operation, decision] = process.argv.slice(2);
const { parseRelease, loadInstance, findLocalDocker, LocalManager, restore, upgrade, commitActivation } = await import(pathToFileURL(bundle).href);
const release = parseRelease(JSON.parse(await readFile(join(resources, "release.json"), "utf8")));
const docker = await findLocalDocker();
const instance = await loadInstance(data, release, async (selected, other) => {
  if (other) await new LocalManager(docker, data, resources, selected).stopInstance(other);
});
const manager = new LocalManager(docker, data, resources, instance);
await manager.start();
const start = manager.start.bind(manager);
manager.start = async (options) => {
  await start(options);
  if (options?.staging) {
    if (decision === "candidate") await commitActivation(data, manager.instance);
    // Deliberately skip finally handlers and the app's before-quit lifecycle.
    process.exit(86);
  }
};
await manager.exclusive(() => operation === "upgrade" ? upgrade(manager, archive, release) : restore(manager, archive, release));
throw new Error("Expected staged exit boundary was not reached");
