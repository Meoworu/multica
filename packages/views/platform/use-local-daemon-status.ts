"use client";

import { useEffect, useState } from "react";

/** Subset of the daemonAPI status shape that the local_directory UI consumes.
 *  Redeclared here so this hook doesn't depend on the desktop preload types. */
interface RecoveryStatus {
  workspaceId?: string;
  reason?: string;
  attempts?: number;
  nextAttemptAt?: number;
  logFailed?: boolean;
  folders?: { project: string; projectId?: string; resource?: string; reason: "missing" | "denied" | "query" | "unauthorized" }[];
}

export interface LocalDaemonStatus extends RecoveryStatus {
  daemonId: string | null;
  deviceName: string | null;
  running: boolean;
  state?: string;
  upgradeTarget?: "app" | "services";
  tools?: string[];
  rescan?: () => Promise<void>;
  recheck?: () => Promise<void>;
}

interface DaemonStatusLike extends RecoveryStatus {
  state:
    | "running"
    | "stopped"
    | "starting"
    | "stopping"
    | "installing_cli"
    | "cli_not_found"
    | "waiting" | "recovery_paused" | "auth_expired" | "no-tools" | "disconnected" | "upgrade_required" | "app_update_required";
  tools?: string[];
  daemonId?: string;
  deviceName?: string;
}

export function notifyLocalWorkspace(id: string) {
  void readDaemonAPI()?.workspace?.(id).catch(() => undefined);
}

interface DaemonAPILike {
  workspace?: (id: string) => Promise<void>;
  rescan?: () => Promise<void>;
  recheck?: () => Promise<void>;
  getStatus?: () => Promise<DaemonStatusLike>;
  onStatusChange?: (cb: (s: DaemonStatusLike) => void) => () => void;
}

function readDaemonAPI(): DaemonAPILike | undefined {
  if (typeof window === "undefined") return undefined;
  return (window as unknown as { daemonAPI?: DaemonAPILike }).daemonAPI;
}

function toStatus(s: DaemonStatusLike | undefined): LocalDaemonStatus {
  if (!s) return { daemonId: null, deviceName: null, running: false, state: "disconnected", rescan:readDaemonAPI()?.rescan };
  return {
    workspaceId:s.workspaceId, reason:s.reason, attempts:s.attempts, nextAttemptAt:s.nextAttemptAt,
    logFailed:s.logFailed, folders:s.folders, recheck:readDaemonAPI()?.recheck,
    upgradeTarget: s.state === "app_update_required" ? "app" : s.state === "upgrade_required" ? "services" : undefined,
    daemonId: s.daemonId ?? null,
    deviceName: s.deviceName ?? null,
    running: s.state === "running", state: s.state, tools: s.tools, rescan: readDaemonAPI()?.rescan,
  };
}

/**
 * Live snapshot of the desktop's local daemon: the daemon_id it registers
 * under, the OS device name, and whether the supervisor is currently running.
 *
 * On web (no `window.daemonAPI`) every field is null/false — components can
 * unconditionally call this hook and branch on `daemonId` to decide whether
 * a local_directory resource matches "this machine".
 *
 * The initial paint reads `getStatus()` once so the UI doesn't flash a
 * "no daemon" state while waiting for the first push from `onStatusChange`.
 */
export function useLocalDaemonStatus(): LocalDaemonStatus {
  const [status, setStatus] = useState<LocalDaemonStatus>(() => ({
    daemonId: null,
    deviceName: null,
    running: false,
  }));

  useEffect(() => {
    const api = readDaemonAPI();
    if (!api) return;
    let cancelled = false;
    let pushed = false;
    if (api.getStatus) {
      api.getStatus().then((s) => {
        if (!cancelled && !pushed) setStatus(toStatus(s));
      }).catch(() => {
        // Ignore — onStatusChange will populate once the daemon comes up.
      });
    }
    const unsubscribe = api.onStatusChange?.((s) => {
      pushed = true;
      setStatus(toStatus(s));
    });
    return () => {
      cancelled = true;
      unsubscribe?.();
    };
  }, []);

  return status;
}
