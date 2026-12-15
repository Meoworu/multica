import { open, rename, rm, statfs } from "node:fs/promises";
import { join } from "node:path";
import { digest, type Disk } from "./runtime-manifest";
import { exists } from "./installation";

export async function diskImage(dir: string, disk: Disk, signal: AbortSignal, progress: (message: string) => void) {
  const target = join(dir, disk.sha512 + ".raw.gz");
  if (await exists(target) && await digest(target, "sha512") === disk.sha512) return target;
  const space = await statfs(dir);
  if (space.bavail * space.bsize < disk.bytes) throw new Error("Free disk space for the local image and retry.");
  const part = target + ".part";
  await rm(part, { force: true });
  const idle = new AbortController();
  const request = AbortSignal.any([signal, idle.signal]);
  const arm = () => setTimeout(() => idle.abort(), 60_000);
  let timer = arm();
  try {
    progress("Downloading the Linux disk image from GitHub for first use");
    let url = new URL(disk.url);
    for (let i = 0; i < 5; i++) {
      if (url.protocol !== "https:" || url.port || url.username || url.password ||
        !["github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"].includes(url.hostname)) break;
      const response = await fetch(url, { signal: request, redirect: "manual", credentials: "omit" });
      const location = response.headers.get("location");
      if (location && response.status >= 300 && response.status < 400) {
        await response.body?.cancel();
        url = new URL(location, url);
        continue;
      }
      if (response.status !== 200 || !response.body) break;
      const file = await open(part, "wx", 0o600);
      let count = 0;
      try {
        for await (const chunk of response.body) {
          if (!chunk.byteLength) continue;
          clearTimeout(timer);
          timer = arm();
          count += chunk.byteLength;
          if (count > disk.bytes) throw new Error("Image exceeds expected length");
          await file.writeFile(chunk);
          progress("Downloading local image " + Math.floor(count / disk.bytes * 100) + "%");
        }
        await file.sync();
      } finally { await file.close(); }
      clearTimeout(timer);
      if (count !== disk.bytes || await digest(part, "sha512") !== disk.sha512) break;
      request.throwIfAborted();
      await rename(part, target);
      return target;
    }
  } catch {
    throw new Error(idle.signal.aborted ? "No download progress for 60 seconds. Check your connection and retry." : "Download interrupted. Check network and disk space, then retry.");
  } finally { clearTimeout(timer); await rm(part, { force: true }); }
  throw new Error("Disk image source or checksum mismatch. Retry from a trusted network.");
}
