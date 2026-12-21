import { parseLocalVersion } from "./local-releases";
import type { UpdateState } from "./local-updates";
import { createHash } from "node:crypto";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { writePrivateJSON } from "./config";

export interface OnlinePreferences { updateChecks: boolean; resourceDownloads: boolean }
export const offlineDefaults: OnlinePreferences = { updateChecks: false, resourceDownloads: false };

export async function onlinePreferences(root: string): Promise<OnlinePreferences> {
  try {
    const raw: unknown = JSON.parse(await readFile(join(root, "online.json"), "utf8"));
    if (!raw || typeof raw !== "object") return { ...offlineDefaults };
    return { updateChecks: "updateChecks" in raw && raw.updateChecks === true, resourceDownloads: "resourceDownloads" in raw && raw.resourceDownloads === true };
  } catch { return { ...offlineDefaults }; }
}

export async function saveOnlinePreferences(root: string, value: OnlinePreferences): Promise<void> {
  await writePrivateJSON(join(root, "online.json"), value);
}

// Only publisher-pinned GETs use this channel; no business data or browser state is forwarded.
export async function optionalDownload(enabled: boolean, source: string, sha256: string): Promise<Uint8Array | undefined> {
  if (!enabled) return undefined;
  const url = new URL(source);
  if (url.protocol !== "https:" || url.username || url.password || url.search || url.hash ||
      (url.port && url.port !== "443") || !/^[a-f0-9]{64}$/.test(sha256)) throw new Error("Invalid publisher-pinned download");
  const response = await fetch(url, { method: "GET", redirect: "error", credentials: "omit", referrerPolicy: "no-referrer", signal: AbortSignal.timeout(30_000) });
  if (!response.ok) throw new Error("Optional download failed");
  const bytes = new Uint8Array(await response.arrayBuffer());
  if (createHash("sha256").update(bytes).digest("hex") !== sha256) throw new Error("Optional download checksum mismatch");
  return bytes;
}

export async function checkPublisherSource(root: string, kind: "update" | "resources", preferences: OnlinePreferences, resources: string): Promise<string> {
  const enabled = kind === "update" ? preferences.updateChecks : preferences.resourceDownloads;
  if (!enabled) return "This optional network operation is disabled.";
  // The initial release ships no network source. An organization can pin an audited
  // source file in a later installer without enabling unrestricted renderer traffic.
  let raw: unknown;
  try { raw = JSON.parse(await readFile(join(resources, "optional-sources.json"), "utf8")); } catch { return "This installer has no publisher-pinned optional source."; }
  if (!raw || typeof raw !== "object" || !(kind in raw)) throw new Error("Invalid optional sources file");
  const entry: unknown = (raw as Record<string, unknown>)[kind];
  if (!entry || typeof entry !== "object" || !("url" in entry) || !("sha256" in entry) || typeof entry.url !== "string" || typeof entry.sha256 !== "string") throw new Error("Invalid optional source");
  const bytes = await optionalDownload(enabled, entry.url, entry.sha256);
  if (bytes) {
    await mkdir(join(root, "downloads"), { recursive: true, mode: 0o700 });
    await writeFile(join(root, "downloads", entry.sha256), bytes, { mode: 0o600 });
  }
  return "Publisher-pinned metadata/resource downloaded and verified. No update was installed automatically.";
}

export async function readUpdateState(root: string): Promise<UpdateState> {
  try {
    const value: unknown = JSON.parse(await readFile(join(root, "update-state.json"), "utf8"));
    if (!value || typeof value !== "object") return {};
    const state: UpdateState = {};
    if ("onboardingDone" in value && value.onboardingDone === true) state.onboardingDone = true;
    const now = Date.now();
    const retain = (version: string, until: unknown) => {
      if (parseLocalVersion(version) && typeof until === "number" && Number.isSafeInteger(until) && until > now) {
        (state.snoozedUntil ??= {})[version] = until;
      }
    };
    // Migrate the previous single-version reminder on the next save.
    if ("snoozeVersion" in value && typeof value.snoozeVersion === "string" && "snoozeUntilMs" in value) {
      retain(value.snoozeVersion, value.snoozeUntilMs);
    }
    if ("snoozedUntil" in value && value.snoozedUntil && typeof value.snoozedUntil === "object") {
      for (const [version, until] of Object.entries(value.snoozedUntil)) retain(version, until);
    }
    return state;
  } catch { return {}; }
}

export function saveUpdateState(root: string, state: UpdateState) {
  return writePrivateJSON(join(root, "update-state.json"), state);
}
