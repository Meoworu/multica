import { randomBytes, randomUUID } from "node:crypto";
import { mkdir, open, readFile, rename } from "node:fs/promises";
import { dirname, join } from "node:path";

export interface LocalRelease {
  schema: 1;
  daemonProtocol?: number;
  resourceProtocol?: number;
  version: string;
  head: string;
  upstream: string;
  patches: string[];
  postgresMajor: 17;
  migration: number;
  architecture: "arm64";
  images: { backend: string; frontend: string; postgres: string };
}

export interface LocalInstance {
  schema: 1;
  id: string;
  webPort: number;
  apiPort: number;
  dbPassword: string;
  jwtSecret: string;
  verificationSecret: string;
  release: LocalRelease;
  grantInstanceId?: string;
}

function record(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw new Error("Invalid local configuration object");
  }
  return value as Record<string, unknown>;
}

function text(value: unknown, pattern: RegExp): string {
  if (typeof value !== "string" || !pattern.test(value)) {
    throw new Error("Invalid local configuration field");
  }
  return value;
}

export function parseRelease(value: unknown): LocalRelease {
  const raw = record(value);
  const images = record(raw.images);
  if (raw.schema !== 1 || raw.postgresMajor !== 17 || raw.architecture !== "arm64") {
    throw new Error("Unsupported local release format, database or architecture");
  }
  if (typeof raw.migration !== "number" || !Number.isSafeInteger(raw.migration) || raw.migration < 0) throw new Error("Invalid release migration version");
  const digest = /^sha256:[a-f0-9]{64}$/;
  if (!Array.isArray(raw.patches)) throw new Error("Missing release patch inventory");
  return {
    schema: 1,
    daemonProtocol: typeof raw.daemonProtocol === "number" ? raw.daemonProtocol : undefined,
    resourceProtocol: typeof raw.resourceProtocol === "number" ? raw.resourceProtocol : undefined,
    version: text(raw.version, /^[a-zA-Z0-9][a-zA-Z0-9.+-]{0,80}$/),
    head: text(raw.head, /^[a-f0-9]{40}$/),
    upstream: text(raw.upstream, /^[a-f0-9]{40}$/),
    patches: raw.patches.map((patch) => text(patch, /^[a-f0-9]{40}$/)),
    postgresMajor: 17,
    migration: raw.migration,
    architecture: "arm64",
    images: {
      backend: text(images.backend, digest),
      frontend: text(images.frontend, digest),
      postgres: text(images.postgres, digest),
    },
  };
}

export function parseInstance(value: unknown): LocalInstance {
  const raw = record(value);
  const port = (value: unknown) => {
    if (typeof value !== "number" || !Number.isInteger(value) || value < 1024 || value > 65535) {
      throw new Error("Invalid local port");
    }
    return value;
  };
  if (raw.schema !== 1) throw new Error("Unsupported local instance format");
  const instance: LocalInstance = {
    schema: 1,
    id: text(raw.id, /^[a-f0-9]{32}$/),
    webPort: port(raw.webPort),
    apiPort: port(raw.apiPort),
    dbPassword: text(raw.dbPassword, /^[a-f0-9]{64}$/),
    jwtSecret: text(raw.jwtSecret, /^[a-f0-9]{64}$/),
    verificationSecret: text(raw.verificationSecret, /^[a-f0-9]{64}$/),
    release: parseRelease(raw.release),
  };
  if (raw.grantInstanceId !== undefined) instance.grantInstanceId = text(raw.grantInstanceId, /^[a-f0-9]{32}$/);
  if (instance.webPort === instance.apiPort) throw new Error("Local ports must differ");
  return instance;
}

export function newInstance(release: LocalRelease): LocalInstance {
  return {
    schema: 1,
    id: randomUUID().replaceAll("-", ""),
    webPort: 41300,
    apiPort: 41880,
    dbPassword: randomBytes(32).toString("hex"),
    jwtSecret: randomBytes(32).toString("hex"),
    verificationSecret: randomBytes(32).toString("hex"),
    release: parseRelease(release),
  };
}

export async function writePrivateJSON(path: string, value: unknown): Promise<void> {
  const temporary = `${path}.${randomUUID()}.tmp`;
  const file = await open(temporary, "wx", 0o600);
  try { await file.writeFile(JSON.stringify(value, null, 2)); await file.sync(); } finally { await file.close(); }
  await rename(temporary, path);
  const directory = await open(dirname(path), "r");
  try { await directory.sync(); } finally { await directory.close(); }
}

interface Activation {
  schema: 1;
  previous: LocalInstance;
  candidate: LocalInstance;
  selection: "pending" | "previous" | "candidate";
}

export async function readActivation(root: string): Promise<Activation | undefined> {
  let serialized: string;
  try { serialized = await readFile(join(root, "activation.json"), "utf8"); }
  catch (error) {
    if (error && typeof error === "object" && "code" in error && error.code === "ENOENT") return undefined;
    throw error;
  }
  const raw = record(JSON.parse(serialized));
  const selection = raw.selection;
  if (raw.schema !== 1 || (selection !== "pending" && selection !== "previous" && selection !== "candidate")) throw new Error("Invalid activation recovery record");
  const previous = parseInstance(raw.previous);
  const candidate = parseInstance(raw.candidate);
  if (previous.id === candidate.id || previous.webPort !== candidate.webPort || previous.apiPort !== candidate.apiPort) throw new Error("Invalid activation instances");
  return { schema: 1, previous, candidate, selection };
}

export async function beginActivation(root: string, previous: LocalInstance, candidate: LocalInstance): Promise<void> {
  const existing = await readActivation(root);
  if (existing && (existing.selection === "pending" || JSON.stringify(existing[existing.selection]) !== JSON.stringify(previous))) {
    throw new Error("Resolve the previous activation with Start before replacing the instance");
  }
  // This durable undo record precedes any replacement of the active selector.
  await writePrivateJSON(join(root, "activation.json"), { schema: 1, previous, candidate, selection: "pending" });
}

export async function commitActivation(root: string, candidate: LocalInstance): Promise<void> {
  const activation = await readActivation(root);
  if (!activation || activation.selection !== "pending" || JSON.stringify(activation.candidate) !== JSON.stringify(candidate)) throw new Error("Missing activation intent");
  await writePrivateJSON(join(root, "instance.json"), candidate);
  await writePrivateJSON(join(root, "activation.json"), { ...activation, selection: "candidate" });
}

export async function resolveActivation(root: string, fallback?: LocalInstance, beforeSelect?: (selected: LocalInstance, unselected?: LocalInstance) => Promise<void>): Promise<LocalInstance | undefined> {
  const activation = await readActivation(root);
  const selected = activation ? activation.selection === "candidate" ? activation.candidate : activation.previous : fallback;
  if (!selected) return undefined;
  await beforeSelect?.(selected, activation ? selected.id === activation.previous.id ? activation.candidate : activation.previous : undefined);
  let current: LocalInstance | undefined;
  try { current = parseInstance(JSON.parse(await readFile(join(root, "instance.json"), "utf8"))); }
  catch (error) {
    if (!(error && typeof error === "object" && "code" in error && error.code === "ENOENT")) throw error;
  }
  if (JSON.stringify(current) !== JSON.stringify(selected)) await writePrivateJSON(join(root, "instance.json"), selected);
  if (activation?.selection === "pending") await writePrivateJSON(join(root, "activation.json"), { ...activation, selection: "previous" });
  // Keep the settled record: deleting it would introduce another ambiguous
  // commit boundary. It remains authoritative if instance.json disagrees.
  const directory = await open(root, "r");
  try { await directory.sync(); } finally { await directory.close(); }
  const persisted = parseInstance(JSON.parse(await readFile(join(root, "instance.json"), "utf8")));
  if (JSON.stringify(persisted) !== JSON.stringify(selected)) throw new Error("Active instance changed during recovery");
  return selected;
}

export async function loadInstance(root: string, release: LocalRelease, beforeSelect?: (selected: LocalInstance, unselected?: LocalInstance) => Promise<void>): Promise<LocalInstance> {
  await mkdir(root, { recursive: true, mode: 0o700 });
  const recovered = await resolveActivation(root, undefined, beforeSelect);
  if (recovered) return recovered;
  let serialized: string;
  try { serialized = await readFile(join(root, "instance.json"), "utf8"); }
  catch (error) {
    if (!(error && typeof error === "object" && "code" in error && error.code === "ENOENT")) throw error;
    const instance = newInstance(release);
    await writePrivateJSON(join(root, "instance.json"), instance);
    return instance;
  }
  const instance = parseInstance(JSON.parse(serialized));
  // Only a missing configuration file initializes an identity. A failure to
  // confirm an existing directory entry must preserve it and block startup.
  const directory = await open(root, "r");
  try { await directory.sync(); } finally { await directory.close(); }
  return instance;
}

export function serviceSnapshot(installationId: string, instance: LocalInstance, bundled: LocalRelease) {
  return {
    installationId, instanceId: instance.id, serviceVersion: instance.release.version,
    bundledVersion: bundled.version, matchesBundle: instance.release.head === bundled.head,
  };
}

export function supports(active: LocalRelease, bundled: LocalRelease, feature: "daemonProtocol" | "resourceProtocol") {
  return active.head === bundled.head || (active[feature] === 1 && bundled[feature] === 1);
}
