import { spawn } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { normalizeResourceSource, type ResourceSource } from "./resource-source";

export interface GitPackage {
  git_commit: string;
  manifest: string;
  files: { path: string; mode: string; content: string }[];
}

const manifestLimit = 2 * 1024 * 1024;
const packageLimit = 16 * 1024 * 1024;
const maxFiles = 4096;
const hashPattern = /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/;

function gitRunner(cwd: string, signal: AbortSignal) {
  // Retain the host's credential helpers and agent, without inheriting Git
  // overrides from the parent shell or forwarding workbench credentials.
  const env = {
    PATH: process.env.PATH, HOME: process.env.HOME, SSH_AUTH_SOCK: process.env.SSH_AUTH_SOCK,
    XDG_CONFIG_HOME: process.env.XDG_CONFIG_HOME,
    GIT_ALLOW_PROTOCOL: "https:ssh", GIT_TERMINAL_PROMPT: "0", GIT_ASKPASS: "/usr/bin/false",
    GIT_SSH_COMMAND: "ssh -o BatchMode=yes -o StrictHostKeyChecking=yes",
    GIT_LITERAL_PATHSPECS: "1", GIT_NO_REPLACE_OBJECTS: "1", LC_ALL: "C",
  };
  return async (args: string[], limit = 4096, input?: string): Promise<Buffer> => {
    signal.throwIfAborted();
    return new Promise((resolve, reject) => {
      const proc = spawn("git", [
        "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
        "-c", "http.followRedirects=false", "-c", "credential.interactive=false",
        "-c", "fetch.fsckObjects=true", ...args,
      ], { cwd, env, detached: true, stdio: ["pipe", "pipe", "ignore"] });
      const chunks: Buffer[] = [];
      let size = 0;
      const stop = () => {
        if (proc.pid) {
          // A fetch may also own SSH or HTTP transport children.
          try { process.kill(-proc.pid, "SIGKILL"); } catch { proc.kill("SIGKILL"); }
        }
      };
      signal.addEventListener("abort", stop, { once: true });
      proc.stdout.on("data", (chunk: Buffer) => {
        size += chunk.length;
        if (size > limit) stop();
        else chunks.push(chunk);
      });
      proc.stdin.on("error", stop);
      proc.stdin.end(input);
      proc.on("error", (error: NodeJS.ErrnoException) => {
        reject(new Error(error.code === "ENOENT" ? "Git not installed" : "Cannot start Git"));
      });
      proc.on("close", code => {
        signal.removeEventListener("abort", stop);
        if (signal.aborted) reject(new Error("Git operation cancelled or timed out"));
        else if (size > limit) reject(new Error("Git resource size limit exceeded"));
        else if (code !== 0) reject(new Error("Git read failed. Check branch and repository access."));
        else resolve(Buffer.concat(chunks));
      });
    });
  };
}

type Git = ReturnType<typeof gitRunner>;

async function withRepository<T>(source: ResourceSource, signal: AbortSignal,
  read: (git: Git, source: ResourceSource, ref: string) => Promise<T>): Promise<T> {
  const validated = normalizeResourceSource(source);
  signal.throwIfAborted();
  const cwd = await mkdtemp(join(tmpdir(), "multica-resource-"));
  try {
    const git = gitRunner(cwd, AbortSignal.any([signal, AbortSignal.timeout(60_000)]));
    await git(["init", "--quiet", "--bare", "--template="]);
    const resolved = await git(["ls-remote", "--get-url", "--", validated.repository]);
    if (resolved.toString() !== validated.repository + "\n") throw new Error("Git repository rewrite denied");
    return await read(git, validated, "refs/heads/" + validated.branch);
  } finally {
    await rm(cwd, { force: true, recursive: true });
  }
}

export function readGitHead(source: ResourceSource, signal: AbortSignal) {
  return withRepository(source, signal, async (git, { repository }, ref) => {
    const raw = await git(["ls-remote", "--exit-code", "--refs", "--", repository, ref]);
    const [oid, name] = raw.toString().trimEnd().split("\t");
    if (!hashPattern.test(oid) || name !== ref) throw new Error("Invalid Git branch");
    return oid;
  });
}

function listedFiles(raw: Buffer) {
  let manifest: unknown;
  try { manifest = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(raw)); }
  catch { throw new Error("Invalid Git resource manifest"); }
  if (!manifest || typeof manifest !== "object" || !("files" in manifest) ||
    !manifest.files || typeof manifest.files !== "object" || Array.isArray(manifest.files)) {
    throw new Error("Invalid Git resource file list");
  }
  const paths = Object.keys(manifest.files);
  if (!paths.length || paths.length > maxFiles || paths.includes("manifest.json")) {
    throw new Error("Invalid Git resource file list");
  }
  return paths;
}

function treeBlobs(raw: Buffer, directory: string) {
  const blobs = new Map<string, { mode: string; oid: string }>();
  const root = directory + "/";
  for (const row of new TextDecoder("utf-8", { fatal: true }).decode(raw).split("\0")) {
    const tab = row.indexOf("\t");
    if (tab < 0) continue;
    const [mode, type, oid] = row.slice(0, tab).split(" ");
    const path = row.slice(tab + 1);
    if (!path.startsWith(root) || type !== "blob" || !hashPattern.test(oid)) continue;
    if (mode === "100644" || mode === "100755") blobs.set(path.slice(root.length), { mode, oid });
  }
  return (path: string) => {
    const file = blobs.get(path);
    if (!file) throw new Error("Missing or unsupported Git resource file");
    return file;
  };
}

export function readGitPackage(source: ResourceSource, signal: AbortSignal): Promise<GitPackage> {
  return withRepository(source, signal, async (git, { repository, directory }, ref) => {
    await git(["fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules",
      "--no-auto-maintenance", "--", repository, ref]);
    const commit = (await git(["rev-parse", "--verify", "FETCH_HEAD^{commit}"])).toString().trim();
    if (!hashPattern.test(commit)) throw new Error("Invalid Git commit");
    const lookup = treeBlobs(await git(["ls-tree", "-rz", commit, "--", directory + "/"], manifestLimit), directory);
    const manifest = await git(["cat-file", "blob", lookup("manifest.json").oid], manifestLimit);
    const entries = listedFiles(manifest).map(path => ({ path, ...lookup(path) }));

    // Only validated object IDs enter batch input. A byte count, not a text
    // delimiter, separates each payload, preserving binary and CRLF files.
    const raw = await git(["cat-file", "--batch"], packageLimit + maxFiles * 100,
      entries.map(file => file.oid + "\n").join(""));
    let offset = 0;
    let total = 0;
    const files = entries.map(({ path, mode, oid }) => {
      const newline = raw.indexOf(10, offset);
      const [id, type, length] = raw.toString("ascii", offset, newline).split(" ");
      const size = Number(length);
      const end = newline + 1 + size;
      if (newline < 0 || id !== oid || type !== "blob" || !Number.isSafeInteger(size) ||
          size < 0 || raw[end] !== 10) throw new Error("Invalid Git blob");
      total += size;
      if (total > packageLimit) throw new Error("Git resource size limit exceeded");
      offset = end + 1;
      return { path, mode, content: raw.toString("base64", newline + 1, end) };
    });
    if (offset !== raw.length) throw new Error("Unexpected Git blob data");
    return { git_commit: commit, manifest: manifest.toString("base64"), files };
  });
}
