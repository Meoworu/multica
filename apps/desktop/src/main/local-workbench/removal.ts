import { lstat, readFile, readdir, rm } from "node:fs/promises";
import { join } from "node:path";
import { writePrivateJSON } from "./config";
import { exists } from "./installation";

export async function assertNoBackups(root: string): Promise<void> {
  const entries = await readdir(root, { withFileTypes: true });
  if (entries.some(entry => entry.name.toLowerCase().endsWith(".multicabackup")) ||
      ["manifest.json", "database.dump", "config.json"].every(name => entries.some(entry => entry.name === name))) {
    throw new Error("Move saved backup bundles outside the installation before deleting.");
  }
  for (const entry of entries) {
    if (entry.isDirectory()) await assertNoBackups(join(root, entry.name));
  }
}

const journal = (base: string) => join(base, "pending-removal.json");
export const pendingRemoval = (base: string) => exists(journal(base));

async function identity(path: string) {
  const stat = await lstat(path, { bigint: true });
  if (!stat.isDirectory() || stat.uid !== BigInt(process.getuid!())) throw new Error("Installation ownership changed.");
  return String(stat.dev) + "-" + String(stat.ino);
}

// The journal outlives both trees. Never take a deletion path from the journal.
export async function ownedDaemon(base: string) {
  const root = join(base,"daemon");
  if (!await exists(root)) return;
  const id = await identity(root);
  const owner = JSON.parse(await readFile(join(root,"owner.json"),"utf8"));
  const runtime = JSON.parse(await readFile(join(base,"runtime","owner.json"),"utf8"));
  if (!/^[a-f0-9]{16}$/.test(runtime.id) || owner.installationId !== runtime.id ||
      (await readFile(join(root,"daemon.id"),"utf8")).trim() !== owner.daemonId ||
      (await readdir(join(root,"profiles"))).some(name => name !== "local-"+runtime.id))
    throw new Error("Cannot verify daemon ownership. Local files retained.");
  await assertNoBackups(root);
  return id;
}

export async function recordRemoval(base: string) {
  await writePrivateJSON(journal(base), {
    daemon: await ownedDaemon(base),
    data: await identity(join(base, "workbench-colima")),
    runtime: await identity(join(base, "runtime")),
  });
}

export async function finishRemoval(base: string) {
  const record: unknown = JSON.parse(await readFile(journal(base), "utf8"));
  if (!record || typeof record !== "object" || !("data" in record) || !("runtime" in record)) {
    throw new Error("Invalid removal record. Local files retained.");
  }
  const targets = [join(base, "workbench-colima"), join(base, "runtime")];
  const ids = [record.data, record.runtime];
  if ("daemon" in record && typeof record.daemon === "string") {
    targets.unshift(join(base,"daemon"));
    ids.unshift(record.daemon);
  }
  for (const [i, path] of targets.entries()) {
    if (!await exists(path)) continue;
    if (await identity(path) !== ids[i]) throw new Error("Installation directory changed. Local files retained.");
    await assertNoBackups(path);
  }
  for (const [i, path] of targets.entries()) {
    if (!await exists(path)) continue;
    if (await identity(path) !== ids[i]) throw new Error("Installation directory changed. Local files retained.");
    await rm(path, { recursive: true });
  }
  await rm(journal(base));
}
