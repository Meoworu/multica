import { randomBytes } from "node:crypto";
import { lstat, mkdir, readFile, readdir, realpath } from "node:fs/promises";
import { join } from "node:path";
import { writePrivateJSON } from "./config";

export async function exists(path: string) {
  try { await lstat(path); return true; }
  catch (error) { if (error instanceof Error && "code" in error && error.code === "ENOENT") return false; throw error; }
}
export async function privateDir(path: string) {
  await mkdir(path, { recursive: true, mode: 0o700 });
  const stat = await lstat(path);
  if (!stat.isDirectory() || stat.uid !== process.getuid?.() || (stat.mode & 0o077) !== 0)
    throw new Error("Unexpected ownership or permissions in local storage. Check the installation.");
}
export async function installation(base: string) {
  const dir = join(base, "runtime");
  const data = join(base, "workbench-colima");
  const file = join(dir, "owner.json");
  await privateDir(dir);
  const location = await realpath(dir);
  if (!await exists(file)) {
    if ((await readdir(dir)).length || await exists(join(data, "instances")) || await exists(join(data, "instance.json")))
      throw new Error("Missing runtime ownership record. Existing data was preserved.");
    await writePrivateJSON(file, { schema: 1, id: randomBytes(8).toString("hex"), location, phase: "created" });
  }
  const owner: unknown = JSON.parse(await readFile(file, "utf8"));
  if (!owner || typeof owner !== "object" || !("schema" in owner) || owner.schema !== 1 || !("location" in owner) || owner.location !== location ||
    !("id" in owner) || typeof owner.id !== "string" || !/^[a-f0-9]{16}$/.test(owner.id))
    throw new Error("Cannot verify ownership of the local environment.");
  await privateDir(data);
  const shared = join(data, "instances");
  await privateDir(shared);
  return {
    dir, shared, id: owner.id, profile: "m" + owner.id.slice(0, 7),
    phase: (phase: string) => writePrivateJSON(file, { ...owner, phase })
  };
}
