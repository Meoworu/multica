import { createReadStream } from "node:fs";
import { mkdir, readFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { once } from "node:events";
import { pipeline } from "node:stream/promises";
import { beginActivation, commitActivation, newInstance, parseInstance, writePrivateJSON, type LocalRelease } from "./config";
import { copyBackupFile, inspectBackup, fileDigest } from "./backup";
import type { LocalManager } from "./manager";

export async function stopPendingImport(manager: LocalManager) {
  const marker = join(manager.root, "import.json");
  let raw: string;
  try { raw = await readFile(marker, "utf8"); }
  catch (error) {
    if (error instanceof Error && "code" in error && error.code === "ENOENT") return;
    throw error;
  }
  const candidate = parseInstance(JSON.parse(raw));
  await manager.stopInstance(candidate);
  await rm(marker);
}

export async function restore(manager: LocalManager, source: string, release: LocalRelease, options: { initial?: true; upgrade?: never } | { upgrade: true; initial?: never } = {}): Promise<void> {
  if (manager.needsRecovery) throw new Error("Confirm instance recovery with Start before restoring another backup");
  const manifest = await inspectBackup(source);
  if (manifest.release.postgresMajor !== release.postgresMajor) throw new Error("Database major version is incompatible");
  if (manifest.release.migration > release.migration) throw new Error("This backup requires a newer local workbench version");
  await manager.prepare(release);
  const previous = manager.instance;
  const staged = newInstance(release);
  // Only an in-place upgrade inherits grants from the active instance, never from backup metadata.
  if (options.upgrade) staged.grantInstanceId = previous.grantInstanceId ?? previous.id;
  staged.webPort = previous.webPort; staged.apiPort = previous.apiPort;
  if (options.initial) {
    await writePrivateJSON(join(manager.root, "import.json"), staged);
  } else {
    await beginActivation(manager.root, previous, staged);
    await manager.stop();
  }
  manager.instance = staged;
  manager.state = "maintenance";
  try {
    await mkdir(join(manager.directory, "uploads"), { recursive: true, mode: 0o700 });
    for (const file of manifest.files.filter((file) => file.path.startsWith("uploads/"))) {
      await copyBackupFile(source, manager.directory, file.path);
      if (await fileDigest(join(manager.directory, file.path)) !== file.sha256) throw new Error("Backup changed during restore");
    }
    await manager.compose(["up", "--detach", "--pull", "never", "--no-build", "postgres"]);
    const postgres = await manager.container("postgres");
    const deadline = Date.now() + 180_000;
    let ready = false;
    while (Date.now() < deadline) {
      try { await manager.docker.run(["exec", postgres, "pg_isready", "-h", "127.0.0.1", "-U", "multica", "-d", "multica"], 10_000); ready = true; break; } catch { await new Promise((resolve) => setTimeout(resolve, 1_000)); }
    }
    if (!ready) throw new Error("Staged database did not start");
    const dump = manifest.files.find((file) => file.path === "database.dump");
    if (!dump || await fileDigest(join(source, "database.dump")) !== dump.sha256) throw new Error("Database backup changed during restore");
    const child = manager.docker.stream(["exec", "-i", postgres, "pg_restore", "-h", "127.0.0.1", "-U", "multica", "-d", "multica", "--clean", "--if-exists", "--no-owner", "--exit-on-error"]);
    child.stdout.resume(); child.stderr.resume();
    const completed = once(child, "close");
    await pipeline(createReadStream(join(source, "database.dump")), child.stdin);
    const [exit] = await completed;
    if (exit !== 0) throw new Error("Staged database restore failed");
    await manager.start({ staging: true });
    if (options.initial) {
      await writePrivateJSON(join(manager.root, "instance.json"), staged);
      await rm(join(manager.root, "import.json"));
      manager.note("Initial backup imported");
      return;
    }
    await commitActivation(manager.root, staged);
    manager.note("Restore/upgrade validated and activated; prior instance retained");
  } catch (error) {
    try { await manager.stop(); } catch { manager.note("Staged instance retained after failure"); }
    if (options.initial) throw error;
    // A failed write may already have renamed instance.json. Restore and verify
    // the durable selection before reopening the original instance to writers.
    await manager.recoverSelection(previous);
    await manager.start();
    // A settled candidate record is the commit decision, including when its
    // rename succeeded but the following sync initially reported an error.
    if (manager.instance.id === staged.id) return;
    throw error;
  }
}
