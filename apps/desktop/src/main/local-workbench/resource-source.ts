import { isIPv6 } from "node:net";

export interface ResourceSource {
  repository: string;
  branch: string;
  directory: string;
}

function relativePath(value: string) {
  return !/[\\:\p{Cc}]/u.test(value) &&
    value.split("/").every(part => part && part !== "." && part !== "..");
}

function normalizeRepository(input: string): string {
  const invalid = () => new Error("Invalid resource repository");
  if (typeof input !== "string" || /[\s\p{Cc}?#%\\]/u.test(input)) throw invalid();
  // Parse before normalization: URL would erase explicit default ports and dot segments.
  const scp = /^([a-z0-9_][a-z0-9_.-]*@[a-z0-9_.-]+):(.+)$/i.exec(input);
  const url = scp ? "ssh://" + scp[1] + "/" + scp[2] : input;
  const match = /^(ssh|https):\/\/(?:([a-z0-9_][a-z0-9_.-]*)@)?([a-z0-9_][a-z0-9_.-]*|\[[a-f0-9:]+\])(?::([0-9]+))?\/(.+)$/i.exec(url);
  if (!match) throw invalid();
  const [, protocol, user, host, port, path] = match;
  const scheme = protocol.toLowerCase();
  if (scheme === "https" && user) throw invalid();
  if (host.startsWith("[") && !isIPv6(host.slice(1, -1))) throw invalid();
  if (port && (Number(port) < 1 || Number(port) > 65535)) throw invalid();
  if (!relativePath(path)) throw invalid();
  return scheme + "://" + (user ? user + "@" : "") + host.toLowerCase() +
    (port ? ":" + port : "") + "/" + path;
}

export function normalizeResourceSource(
  { repository, branch, directory = "multica" }: Omit<ResourceSource, "directory"> & { directory?: string },
): ResourceSource {
  if (typeof branch !== "string" || !relativePath(branch) || branch === "HEAD" ||
    branch.startsWith("-") || branch.endsWith(".") || branch.includes("..") ||
    branch.includes("@{") || /[ ~^?*[]/.test(branch) ||
    branch.split("/").some(part => part.startsWith(".") || part.endsWith(".lock"))) {
    throw new Error("Invalid resource branch");
  }
  if (typeof directory !== "string") throw new Error("Invalid resource directory");
  const path = directory.replace(/\/$/, "");
  if (!relativePath(path)) throw new Error("Invalid resource directory");
  return { repository: normalizeRepository(repository), branch, directory: path };
}
