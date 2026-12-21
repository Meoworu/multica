import { z } from "zod";

export const repository = "Meoworu/multica";
type Version = { raw: string; parts: bigint[] };
export type Candidate = Readonly<{ version: string; url: string; summary: string }>;
export type CheckResult =
  | { kind: "available"; candidate: Candidate }
  | { kind: "current" | "invalidCurrent" | "unavailable" | "noRelease" | "invalidTag" | "invalidAsset" };

export function parseLocalVersion(raw: string): Version | undefined {
  const match = /^(\d+)\.(\d+)\.(\d+)-local\.(\d+)$/.exec(raw);
  return match ? { raw, parts: match.slice(1).map(BigInt) } : undefined;
}

function newer(a: Version, b: Version): boolean {
  for (let i = 0; i < 4; i++) {
    if (a.parts[i] !== b.parts[i]) return a.parts[i] > b.parts[i];
  }
  return false;
}

function filename(version: string) {
  return `multica-local-${version}-mac-arm64.dmg`;
}

export function downloadUrl(version: string) {
  return `https://github.com/${repository}/releases/download/local-v${version}/${filename(version)}`;
}

const pageSchema = z.array(z.object({
  tag_name: z.string(), draft: z.boolean(), prerelease: z.boolean(),
  published_at: z.string().nullable(), body: z.string().nullish(),
  assets: z.array(z.object({
    name: z.string(), state: z.string(), browser_download_url: z.string(),
  })),
}));

function hasNext(link: string | null) {
  if (link === null) return false;
  let next = false;
  for (const entry of link.split(/,\s*(?=<)/)) {
    const rel = /^<[^>]+>;\s*rel="(next|last|first|prev)"$/.exec(entry.trim());
    if (!rel) throw new Error("Invalid pagination");
    if (rel[1] === "next") next = true;
  }
  return next;
}

export async function checkReleases(raw: string, signal: AbortSignal, request = fetch): Promise<CheckResult> {
  const current = parseLocalVersion(raw);
  if (!current) return { kind: "invalidCurrent" };
  const deadline = AbortSignal.any([signal, AbortSignal.timeout(15_000)]);
  let best: { version: Version; candidate: Candidate } | undefined;
  let brokenNewer = false;
  let reason: "noRelease" | "invalidTag" | "invalidAsset" = "noRelease";
  try {
    for (let page = 1; ; page++) {
      deadline.throwIfAborted();
      const response = await request(`https://api.github.com/repos/${repository}/releases?per_page=100&page=${page}`, {
        headers: { Accept: "application/vnd.github+json", "User-Agent": "Multica-Local" },
        signal: deadline, credentials: "omit", redirect: "error",
      });
      if (response.status !== 200) return { kind: "unavailable" };
      for (const item of pageSchema.parse(await response.json())) {
        if (item.draft || item.prerelease || !item.published_at || !Number.isFinite(Date.parse(item.published_at))) continue;
        if (!item.tag_name.startsWith("local-v")) continue;
        const version = parseLocalVersion(item.tag_name.slice(7));
        if (!version) {
          if (reason === "noRelease") reason = "invalidTag";
          continue;
        }
        const assets = item.assets.filter(asset => asset.name === filename(version.raw));
        const url = downloadUrl(version.raw);
        if (assets.length !== 1 || assets[0].state !== "uploaded" || assets[0].browser_download_url !== url) {
          reason = "invalidAsset";
          brokenNewer ||= newer(version, current);
          continue;
        }
        if (!best || newer(version, best.version)) {
          const summary = Array.from((item.body ?? "").replace(/[\p{Cc}\u202a-\u202e\u2066-\u2069]/gu, " ").trim()).slice(0, 500).join("");
          best = { version, candidate: Object.freeze({ version: version.raw, url, summary }) };
        }
      }
      deadline.throwIfAborted();
      if (!hasNext(response.headers.get("link"))) break;
    }
  } catch {
    return { kind: "unavailable" };
  }
  if (!best) return { kind: reason };
  if (newer(best.version, current)) return { kind: "available", candidate: best.candidate };
  return { kind: brokenNewer ? "invalidAsset" : "current" };
}
