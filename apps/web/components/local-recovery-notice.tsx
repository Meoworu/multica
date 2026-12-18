"use client";

import Link from "next/link";
import { useWorkspacePaths } from "@multica/core/paths";
import { useWorkspaceId } from "@multica/core/hooks";
import { useT } from "@multica/views/i18n";
import { useLocalDaemonStatus } from "@multica/views/platform";

export function LocalRecoveryNotice() {
  const local = useLocalDaemonStatus();
  const workspace = useWorkspaceId();
  const paths = useWorkspacePaths();
  const { t } = useT("projects");
  if (!workspace || local.workspaceId !== workspace) return null;
  const folders = local.folders ?? [];
  const retry = ["waiting","disconnected","recovery_paused","auth_expired"].includes(local.state ?? "");
  if (!retry && !folders.length && !local.logFailed) return null;
  const next = local.nextAttemptAt ?? 0;
  const message = local.reason === "cleanup" ? t($ => $.resources.cleanup)
    : local.reason === "auth" ? t($ => $.resources.sign_in)
    : local.state === "recovery_paused" ? t($ => $.resources.paused)
    : local.state === "waiting" ? t($ => $.resources.recovering) : t($ => $.resources.local_offline);
  return (
    <aside role="status" className="fixed bottom-4 right-4 z-50 max-h-60 max-w-sm overflow-auto rounded-md border bg-background p-3 text-caption shadow-floating">
      {retry && <div>
        {message} · {local.attempts ?? 0}
        {local.state === "waiting" && next > 0 &&
          <span> · {new Date(next).toLocaleTimeString()}</span>}
        <button type="button" className="ml-2 underline" onClick={() => void local.rescan?.().catch(() => undefined)}>
          {t($ => $.resources.retry_service)}
        </button>
      </div>}
      {folders.map((folder,index) => <div key={folder.resource ?? index}>
        {folder.projectId && <Link className="mr-2 underline" href={paths.projectDetail(folder.projectId)}>{folder.project}</Link>}
        {folder.reason === "missing" ? t($ => $.resources.folder_missing)
          : folder.reason === "denied" ? t($ => $.resources.folder_denied)
          : folder.reason === "unauthorized" ? t($ => $.resources.local_reauthorize)
          : t($ => $.resources.query_failed)}
      </div>)}
      {!!folders.length && <button type="button" className="underline" onClick={() => void local.recheck?.().catch(() => undefined)}>
        {t($ => $.resources.recheck)}
      </button>}
      {local.logFailed && <div>{t($ => $.resources.log_failed)}</div>}
    </aside>
  );
}
