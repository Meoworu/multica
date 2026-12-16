"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { canChangeDemand, demandOptions, demandArchiveOptions, useChangeDemand, type DemandInput } from "@multica/core/issues";
import type { ProjectResource, LocalDirectoryResourceRef } from "@multica/core/types";
import { projectResourcesOptions } from "@multica/core/projects";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useDownloadAttachment } from "../../editor/use-download-attachment";
import { useT } from "../../i18n";
import { useLocalDaemonStatus } from "../../platform";
import { DemandApproval } from "./demand-approval";

interface Props {
  wsId: string;
  issueId: string;
  projectId: string;
  userId?: string;
  squad: boolean;
}

export function DemandPanel(props: Props) {
  const { daemonId } = useLocalDaemonStatus();
  const { data = [] } = useQuery({
    ...projectResourcesOptions(props.wsId, props.projectId),
    enabled: Boolean(daemonId && props.projectId),
  });
  if (!daemonId) return null;
  const targets = data.filter((x): x is ProjectResource & { resource_ref: LocalDirectoryResourceRef } => x.resource_type === "local_directory").filter(x =>
    x.resource_ref.daemon_id === daemonId && x.resource_ref.execution_mode === "worktree");
  if (!targets.length) return null;
  return <DemandForm key={props.issueId} {...props} daemon={daemonId} targets={targets.map(x => ({
    id: x.id, label: x.label || String(x.resource_ref.local_path),
  }))} />;
}

function DemandForm({ wsId, issueId, squad, userId, daemon, targets }: Props & {
  targets: { id: string; label: string }[];
  daemon: string;
}) {
  const { t } = useT("issues");
  const [pmo, setPmo] = useState("");
  const [branch, setBranch] = useState("");
  const [remote, setRemote] = useState("origin");
  const [resource, setResource] = useState(targets[0]?.id ?? "");
  const query = useQuery(demandOptions(wsId, issueId));
  const d = query.data;
  const change = useChangeDemand(wsId, issueId);
  const download = useDownloadAttachment();
  const files = useQuery(demandArchiveOptions(wsId, issueId, d?.run_id ?? "", d?.state.manifest_digest ?? ""));
  if (d === undefined || (d && d.daemon_id !== daemon)) return null;
  const send = (op: "start" | "resume" | "takeover" | "decision" | "cancel", input: DemandInput = {}) => {
    change.mutate({ op, input: { ...input, request_id: crypto.randomUUID(),
      ...(d && { revision: d.revision, demand_id: d.id, run_id: d.run_id }),
    } });
  };
  const start = (entry: string) => send("start", { entry, resource_id: resource,
    pmo: pmo.trim(), branch_number: branch.trim(), remote: remote.trim() });
  const ready = pmo.trim() && remote.trim() && targets.some(x => x.id === resource);
  const allowed = d && d.actor_id === userId && canChangeDemand(d) && !query.isError;
  return (
    <details className="mt-3 rounded-md border px-3 py-2 text-caption" open={!!d}>
      <summary className="cursor-pointer font-medium">{t($ => $.demand.title)} {d?.pmo} {d?.status}</summary>
      <fieldset disabled={change.isPending || query.isFetching} className="mt-2 min-w-0 space-y-2">
        {!d ? (
          <>
            {targets.map(x => <label key={x.id} className="flex gap-2 break-all">
              <input type="radio" name={issueId} checked={resource === x.id} onChange={() => setResource(x.id)} />{x.label}
            </label>)}
            <div className="grid gap-2 sm:grid-cols-3">
              <label>PMO<Input value={pmo} onChange={e => setPmo(e.target.value)} /></label>
              <label>{t($ => $.demand.branch)}<Input value={branch} placeholder={pmo} onChange={e => setBranch(e.target.value)} /></label>
              <label>{t($ => $.demand.remote)}<Input value={remote} onChange={e => setRemote(e.target.value)} /></label>
            </div>
            <p className="break-all">{remote.trim()}/{branch.trim() || pmo.trim()}</p>
            <div className="flex gap-2">
              {squad && <Button size="sm" disabled={!ready} onClick={() => start("squad")}>{t($ => $.demand.squad)}</Button>}
              <Button size="sm" variant="outline" disabled={!ready} onClick={() => start("flash")}>{t($ => $.demand.flash)}</Button>
            </div>
          </>
        ) : (
          <>
            <p className="break-all">{d.remote}/{d.branch} · {d.owner} · {d.state.role_key} · {d.phase} × {d.round}</p>
            {d.status !== "released" && <p className="break-all">{d.state.worktree}</p>}
            {d.run_id && <p><code>{d.run_id}</code></p>}
            {d.blocked_reason && <p role="alert" className="text-destructive">{d.blocked_reason}</p>}
            {d.state.receipt && <p className="break-all">SHA {d.state.receipt.pushedCommit} {d.state.receipt.betaTaskId && "Beta " + d.state.receipt.betaTaskId}</p>}
            {allowed && d.status === "awaiting_user" && !d.active_task_id &&
              <DemandApproval key={d.id + ":" + d.revision} item={d} submit={input => send("decision", input)} />}
            {allowed && <div className="flex flex-wrap gap-2">
              {d.owner === "squad" && d.status !== "cancelled_retained" &&
                <Button size="sm" variant="outline" onClick={() => send("takeover")}>{t($ => $.demand.takeover)}</Button>}
              {(d.active_task_id || d.status === "blocked" || d.status === "cancelled_retained") &&
                <Button size="sm" variant="outline" onClick={() => send("resume", { action: d.phase })}>{t($ => $.demand.resume)}</Button>}
              {d.status !== "cancelled_retained" &&
                <Button size="sm" variant="ghost" onClick={() => send("cancel")}>{t($ => $.demand.stop)}</Button>}
            </div>}
            {files.data?.map(file => (
              <Button key={file.attachment_id} size="sm" variant="link" title={file.sha256}
                onClick={() => void download(file.attachment_id, wsId)}>{file.relative_path}</Button>
            ))}
          </>
        )}
        {change.error && <p role="alert" className="text-destructive">{change.error.message}</p>}
      </fieldset>
    </details>
  );
}
