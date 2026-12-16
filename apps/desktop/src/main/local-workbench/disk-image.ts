import { createHash, randomUUID } from "node:crypto";
import { constants } from "node:fs";
import { open, rename, rm, statfs } from "node:fs/promises";
import { join } from "node:path";
import type { Disk } from "./runtime-manifest";

async function available(dir: string) {
  const space = await statfs(dir);
  return space.bavail * space.bsize;
}

const damaged = "The bundled system image is missing or damaged. Reinstall the complete Multica Local package.";

export async function diskImage(dir: string, tools: string, disk: Disk, signal: AbortSignal,
  progress: (message: string) => void, freeSpace = available) {
  const target = join(dir, disk.sha512 + ".raw.gz");
  const source = join(tools, "disk.raw.gz");
  const part = target + "." + randomUUID() + ".part";
  async function check(path: string, stage: string, copy = false) {
    const input = await open(path, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK);
    try {
      const info = await input.stat();
      if (!info.isFile() || info.size !== disk.bytes) return false;
      const hash = createHash("sha512");
      const output = copy ? await open(part, "wx", 0o600) : undefined;
      try {
        let bytes = 0;
        let last = -1;
        for await (const chunk of input.createReadStream({ autoClose: false, highWaterMark: 1024 * 1024 })) {
          signal.throwIfAborted();
          bytes += chunk.length;
          if (bytes > disk.bytes) return false;
          hash.update(chunk);
          if (output) await output.writeFile(chunk);
          const percent = Math.floor(bytes * 100 / disk.bytes);
          if (percent !== last) progress(stage + " " + bytes + " of " + disk.bytes + " bytes · " + percent + "%");
          last = percent;
        }
        signal.throwIfAborted();
        await output?.sync();
        return bytes === disk.bytes && hash.digest("hex") === disk.sha512;
      } finally { await output?.close(); }
    } finally { await input.close(); }
  }

  signal.throwIfAborted();
  const valid = await check(source, "Checking bundled image").catch(() => false);
  signal.throwIfAborted();
  if (!valid) throw new Error(damaged);
  if (await check(target, "Checking local image").catch(() => false)) return target;
  signal.throwIfAborted();
  if (await freeSpace(dir) < disk.bytes) throw new Error("Free disk space for the local image and retry.");
  try {
    if (!await check(source, "Copying local image", true) || !await check(part, "Verifying local image"))
      throw new Error(damaged);
    signal.throwIfAborted();
    await rename(part, target);
    return target;
  } finally { await rm(part, { force: true }); }
}
