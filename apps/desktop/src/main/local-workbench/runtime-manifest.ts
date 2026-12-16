import { createHash } from "node:crypto";
import { createReadStream } from "node:fs";
import { readFile, realpath } from "node:fs/promises";
import { resolve, sep } from "node:path";

export interface Disk { url: string; bytes: number; sha512: string; colima: string }
interface Component { name: string; version: string; source: string; path: string; license: string; sha256: string }

function valid(check: unknown): asserts check {
  if (!check) throw new Error("Invalid runtime package. Reinstall Multica Local from a trusted source.");
}
function object(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}
export function parseManifest(raw: unknown, system: string) {
  valid(object(raw) && raw.schema === 1 && raw.architecture === "arm64" && raw.minimumSystemVersion === "13.0.0");
  if (!/^\d+\.\d+(\.\d+)?$/.test(system) || Number(system.split(".")[0]) < 13) throw new Error("Multica Local requires macOS 13 or later.");
  valid(Array.isArray(raw.components));
  const names = new Set<string>();
  const components = raw.components.map((c: unknown): Component => {
    valid(object(c) && typeof c.name === "string" && !names.has(c.name) && typeof c.path === "string" &&
      typeof c.license === "string" && typeof c.version === "string" && c.version &&
      typeof c.source === "string" && c.source.startsWith("https://") &&
      typeof c.sha256 === "string" && /^[a-f0-9]{64}$/.test(c.sha256));
    names.add(c.name);
    return { name: c.name, path: c.path, version: c.version, source: c.source, license: c.license, sha256: c.sha256 };
  });
  for (const name of ["colima", "limactl", "docker", "docker-compose", "multica"]) valid(components.some(c => c.name === name && c.path === "bin/" + name));
  const d = raw.disk;
  valid(object(d) && typeof d.url === "string" && /^https:\/\/github\.com\/abiosoft\/colima-core\/releases\/download\/v[\d.]+\/[\w.-]+\.raw\.gz$/.test(d.url)
    && typeof d.bytes === "number" && Number.isSafeInteger(d.bytes) && d.bytes > 0
    && typeof d.sha512 === "string" && /^[a-f0-9]{128}$/.test(d.sha512) && typeof d.colima === "string" && d.colima === components.find(c => c.name === "colima")?.version);
  return { components, disk: { url: d.url, bytes: d.bytes, sha512: d.sha512, colima: d.colima } };
}

export async function digest(file: string, algorithm: string) {
  const hash = createHash(algorithm);
  for await (const part of createReadStream(file)) hash.update(part);
  return hash.digest("hex");
}
export async function checkFile(root: string, file: string, expected?: string) {
  valid(file && !file.startsWith("/") && !file.split("/").includes(".."));
  const path = await realpath(resolve(root, file));
  valid(path.startsWith(await realpath(root) + sep));
  if (expected) valid(await digest(path, "sha256") === expected);
}
export async function verifyRuntime(root: string, system: string) {
  const manifest = parseManifest(JSON.parse(await readFile(resolve(root, "runtime.json"), "utf8")), system);
  for (const component of manifest.components) {
    await checkFile(root, component.path, component.sha256);
    await checkFile(root, component.license);
  }
  return manifest.disk;
}
