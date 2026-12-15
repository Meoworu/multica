import { createHash } from "node:crypto";
import { createReadStream, createWriteStream } from "node:fs";
import { copyFile, lstat, mkdir, readFile, readdir, realpath } from "node:fs/promises";
import { homedir } from "node:os";
import { exists } from "./installation";
import { dirname, isAbsolute, join, relative, sep } from "node:path";
import { once } from "node:events";
import { pipeline } from "node:stream/promises";
import { parseInstance, parseRelease, writePrivateJSON, type LocalRelease } from "./config";
import type { LocalManager } from "./manager";

interface BackupFile { path: string; size: number; sha256: string }
export interface BackupManifest { schema: 1; release: LocalRelease; files: BackupFile[] }

export function safeBackupPath(path: unknown): string {
  if (typeof path !== "string" || path.includes("\\") || path.includes("\0") ||
      path.split("/").some((part) => !part || part === "." || part === "..") ||
      !(path === "database.dump" || path === "config.json" || path.startsWith("uploads/"))) {
    throw new Error("Unsafe backup entry");
  }
  return path;
}

export async function fileDigest(path: string): Promise<string> {
  const hash = createHash("sha256");
  await pipeline(createReadStream(path), hash);
  return hash.digest("hex");
}

async function regularFile(root: string, entry: string): Promise<string> {
  const path = join(root, safeBackupPath(entry));
  const canonicalRoot = await realpath(root);
  const canonical = await realpath(path);
  const difference = relative(canonicalRoot, canonical);
  if (difference.startsWith(`..${sep}`) || difference === ".." || isAbsolute(difference) ||
      (await lstat(path)).isSymbolicLink() || !(await lstat(path)).isFile()) {
    throw new Error("Backup contains a link or an invalid file");
  }
  let component = root;
  for (const part of entry.split("/")) {
    component = join(component, part);
    if ((await lstat(component)).isSymbolicLink()) throw new Error("Backup contains a symbolic link");
  }
  return path;
}

async function filesUnder(root: string, prefix = "uploads"): Promise<string[]> {
  const result: string[] = [];
  for (const entry of await readdir(join(root, prefix), { withFileTypes: true })) {
    const path = `${prefix}/${entry.name}`;
    if (entry.isSymbolicLink()) throw new Error("Attachments contain a symbolic link; backup refused");
    if (entry.isDirectory()) result.push(...await filesUnder(root, path));
    else if (entry.isFile()) result.push(path);
    else throw new Error("Attachments contain an unsupported file");
  }
  return result;
}

export async function inspectBackup(root: string): Promise<BackupManifest> {
  const manifestPath = join(root, "manifest.json");
  if ((await lstat(manifestPath)).isSymbolicLink() || (await lstat(manifestPath)).size > 16 * 1024 * 1024) throw new Error("Invalid backup manifest");
  const raw: unknown = JSON.parse(await readFile(manifestPath, "utf8"));
  if (!raw || typeof raw !== "object" || !("schema" in raw) || raw.schema !== 1 ||
      !("release" in raw) || !("files" in raw) || !Array.isArray(raw.files)) throw new Error("Unsupported backup format");
  const seen = new Set<string>();
  const files: BackupFile[] = [];
  for (const entry of raw.files) {
    if (!entry || typeof entry !== "object") throw new Error("Invalid backup entry");
    const path = safeBackupPath(entry.path);
    if (seen.has(path) || !Number.isSafeInteger(entry.size) || entry.size < 0 || !/^[a-f0-9]{64}$/.test(entry.sha256)) throw new Error("Invalid backup entry");
    seen.add(path);
    const file = await regularFile(root, path);
    if ((await lstat(file)).size !== entry.size || await fileDigest(file) !== entry.sha256) throw new Error("Backup checksum mismatch");
    files.push({ path, size: entry.size, sha256: entry.sha256 });
  }
  if (!seen.has("database.dump") || !seen.has("config.json")) throw new Error("Incomplete backup");
  const instance = parseInstance(JSON.parse(await readFile(join(root, "config.json"), "utf8")));
  const release = parseRelease(raw.release);
  if (JSON.stringify(instance.release) !== JSON.stringify(release)) throw new Error("Backup configuration and release disagree");
  return { schema: 1, release, files };
}

export async function copyBackupFile(source: string, target: string, path: string): Promise<void> {
  const file = await regularFile(source, path);
  const destination = join(target, safeBackupPath(path));
  await mkdir(join(destination, ".."), { recursive: true, mode: 0o700 });
  await copyFile(file, destination);
}

export async function backup(manager: LocalManager, destination: string, resumeWriters = true, active = () => true): Promise<void> {
  const parent = await realpath(dirname(destination));
  for (const root of [manager.root, join(dirname(manager.root), "runtime"), join(homedir(), ".multica-local")]) {
    if (!await exists(root)) continue;
    const difference = relative(await realpath(root), parent);
    if (difference !== ".." && !difference.startsWith(".." + sep) && !isAbsolute(difference)) {
      throw new Error("Save backups outside all local application and machine directories.");
    }
  }
  if (manager.state !== "ready") throw new Error("Start the workbench before backing it up");
  await mkdir(destination, { mode: 0o700 });
  manager.state = "maintenance";
  let outcome: { ok: true } | { ok: false; error: unknown } = { ok: true };
  try {
    await manager.compose(["stop", "frontend", "backend"]);
    const child = manager.docker.stream(["exec", await manager.container("postgres"), "pg_dump", "-U", "multica", "-d", "multica", "-Fc", "--no-owner",
      "--exclude-table-data=verification_code", "--exclude-table-data=verification_code_lockout", "--exclude-table-data=*_token"]);
    child.stdin.end(); child.stderr.resume();
    const completed = once(child, "close");
    await pipeline(child.stdout, createWriteStream(join(destination, "database.dump"), { mode: 0o600, flags: "wx" }));
    const [exit] = await completed;
    if (exit !== 0) throw new Error("Database backup failed; the incomplete backup must not be used");
    await writePrivateJSON(join(destination, "config.json"), manager.instance);
    await mkdir(join(destination, "uploads"), { mode: 0o700 });
    const paths = ["database.dump", "config.json"];
    for (const path of await filesUnder(manager.directory)) {
      await copyBackupFile(manager.directory, destination, path);
      paths.push(path);
    }
    const files: BackupFile[] = [];
    for (const path of paths) files.push({ path, size: (await lstat(join(destination, path))).size, sha256: await fileDigest(join(destination, path)) });
    await writePrivateJSON(join(destination, "manifest.json"), { schema: 1, release: manager.instance.release, files });
    manager.note("Consistent local backup completed");
  } catch (error) { outcome = { ok: false, error }; }
  // Upgrades retain the write pause through staging and durable activation.
  // A failed snapshot still restores the original services before reporting failure.
  if (outcome.ok && !resumeWriters) return;
  if (active()) {
    try {
      await manager.compose(["start", "backend", "frontend"]);
      await manager.waitForServices(active);
      if (active()) manager.state = "ready";
    } catch (error) { manager.state = "error"; throw error; }
  }
  if (!outcome.ok) throw outcome.error;
}
