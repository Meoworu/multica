"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { GeneralProgress } from "./general-progress";
import { demandEntryOptions, demandOptions, useChangeDemand, type DemandInput } from "@multica/core/issues";
import type { ProjectResource, LocalDirectoryResourceRef } from "@multica/core/types";
import { projectResourcesOptions } from "@multica/core/projects";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";
import { useLocalDaemonStatus } from "../../platform";
import { demandQuestionTarget, DemandQuestion, DemandSource } from "./demand-question";
import { DemandMaterials } from "./demand-materials";
import { DemandHistory } from "./demand-history";
import { DemandApproval } from "./demand-approval";

interface Props {
  inlineQuestions?:string[];
  wsId: string;
  issueId: string;
  projectId: string;
  userId?: string;
  squadId?: string | null;
}

export function DemandPanel(props: Props) {
  const { daemonId } = useLocalDaemonStatus();
  const localWeb = typeof window !== "undefined" && typeof process !== "undefined" &&
    process.env.NEXT_PUBLIC_LOCAL_WORKBENCH === "1" && window.location.hostname === "127.0.0.1";
  const { data = [],isLoading:resourcesLoading,isError:resourcesError,refetch:refreshResources } = useQuery({
    ...projectResourcesOptions(props.wsId, props.projectId),
    enabled: Boolean((daemonId || localWeb) && props.projectId),
  });

  if (!daemonId && !localWeb && (typeof window === "undefined" || !("daemonAPI" in window))) return null;
  const targets = data.filter((x): x is ProjectResource & { resource_ref: LocalDirectoryResourceRef } => x.resource_type === "local_directory").filter(x =>
    (!daemonId && localWeb) || x.resource_ref.daemon_id === daemonId);

  return <DemandForm key={[props.wsId, props.issueId, props.squadId,props.userId, daemonId].join("/")} {...props} resourcesLoading={resourcesLoading} resourcesError={resourcesError} retryResources={refreshResources} daemon={daemonId??""} targets={targets.map(x => ({
    id: x.id, label: x.label || String(x.resource_ref.local_path),
  }))} />;
}

function DemandForm({ inlineQuestions, wsId, issueId, userId, squadId, daemon, targets, resourcesLoading,resourcesError,retryResources }: Props & {
  targets: { id: string; label: string }[];
  daemon: string;resourcesLoading:boolean;resourcesError:boolean;retryResources:()=>void;
}) {
  const { t } = useT("issues");
  const [editing, setEditing] = useState(false);
  const [techDoc, setTechDoc] = useState("");
  const [pmo, setPmo] = useState("");
  const [branch, setBranch] = useState("");
  const [requirement, setRequirement] = useState("");

  const [chosen, setResource] = useState("");
  const resource=targets.find(x=>x.id===chosen)?.id??(targets.length===1 ? targets[0]?.id : undefined)??"";
  const query = useQuery(demandOptions(wsId, issueId,userId));
  const d = query.data;
  const entry = useQuery({
    ...demandEntryOptions(wsId, issueId, squadId ?? ""),
    enabled: d === null && !!squadId,
  });
  const change = useChangeDemand(wsId, issueId);
  if(resourcesLoading||!userId)return null;
  if(resourcesError||query.isError || (!d && squadId && entry.isError)) {
    return <><DemandHistory user={userId} ws={wsId} issue={issueId} reason="load_failed"/><Button size="sm" variant="outline" onClick={() => void (resourcesError?retryResources():query.isError ? query.refetch() : entry.refetch())}>
      {t($ => $.demand.retry)}
    </Button></>;
  }
  if (d === undefined) return null;
  if(d?.state.upgrade_required) return <p>{d.blocked_reason || t($=>$.demand.unavailable)}</p>;
  const unavailable=d&&(!daemon||d.daemon_id!==daemon||!targets.some(x=>x.id===d.resource_id))
  const history=d?.state.confirm_version===1?<DemandHistory user={userId} ws={wsId} issue={issueId} reason={!daemon?"no_device":unavailable?"device_mismatch":undefined}/>:null
  if(d&&unavailable&&d.resource_id&&!d.preparation)return d.workflow_version==="direct"?<>{t($=>$.demand.confirmDevice)}{history}</>:null;
  if (!d && squadId && (!entry.data || !entry.data.entry)) return null;
  if (!d && squadId && !entry.data?.available) return (
    <div>{t($ => $.demand.unavailable)} <Button size="sm" onClick={() => void entry.refetch()}>{t($ => $.demand.retry)}</Button></div>
  );
  if (d?.workflow_version && !["general-v1", "direct"].includes(d.workflow_version)) {
    return <p>{t($ => $.demand.unknownStage)}</p>;
  }
  const general = d ? d.workflow_version === "general-v1" : entry.data?.entry === "general";
  const send = (op: "edit" | "redevelop" | "start" | "resume" | "decision" | "cancel", input: DemandInput = {}) => {
    change.mutate({ op, input: { ...input, ...(general && {entry:"general"}), request_id: crypto.randomUUID(),
      ...(d?.state.interaction && op==="decision" && ["product","planning"].includes(d.phase) && {phase:d.phase}),

      ...(d && { revision: d.revision, demand_id: d.id, run_id: d.run_id }),
    } });
  };
  function preparationMessage(reason: string, status: string) {
    if (status === "active") return t($ => $.demand.stepRunning);
    if (reason === "invalid_development_input") return t($ => $.demand.checkTarget);
    if (reason.startsWith("resource_")) return t($ => $.demand.checkDirectory);
    if (["dispatch_unavailable", "assignee_unavailable", "development_target_conflict"].includes(reason)) return t($ => $.demand.checkDispatch);
    if (["waiting_for_writer", "directory_busy"].includes(reason)) return t($ => $.demand.waitPrevious);
    if (reason) return t($ => $.demand.workspaceRecovery);
    return status === "ready" ? t($ => $.demand.stepDone) : t($ => $.demand.preparingBranch);
  }
  const inline=!!inlineQuestions?.length && d?.workflow_version==="direct";
  const allowed = !!userId && d?.actor_id === userId && (d.status !== "awaiting_user" || d.can_answer !== false) && !query.isError && !d?.active_task_id;
  return (
    <details className="mt-3 rounded-md border px-3 py-2 text-caption" open={!!d || general}>
      <summary className="cursor-pointer font-medium">{general ? t($ => $.demand.general) : t($ => $.demand.title)} {d?.pmo} {d?.branch}</summary>
      <fieldset id={!inline && allowed && d ? demandQuestionTarget(d.status,d.state.question_id,d.run_id,d.state.manual) : undefined} disabled={change.isPending} className="mt-2 min-w-0 space-y-2">
        {!d ? (
          <>
            {targets.map(x => <label key={x.id} className="flex gap-2 break-all">
              <input type="radio" name={issueId} checked={resource === x.id} onChange={() => setResource(x.id)} />{x.label}
            </label>)}
            <label>PMO<Input required value={pmo} onChange={e => setPmo(e.target.value)} /></label>
            <label>{general ? t($ => $.demand.generalBranch) : t($ => $.demand.branch)}<Input value={branch} placeholder={pmo.trim() || (general ? "general/" + issueId : "")} onChange={e => setBranch(e.target.value)} /></label>
            {general && squadId ? (<>
              <label>{t($ => $.demand.materialRequirement)}<Textarea value={requirement} maxLength={8192} onChange={e => setRequirement(e.target.value)} /></label>
              <Button size="sm" disabled={!pmo.trim() || !targets.some(x => x.id === resource) || entry.isFetching}
                onClick={() => send("start", {
                  squad_id:squadId, resource_id:resource,
                  ...(pmo.trim() && {pmo:pmo.trim()}), ...(branch.trim() && {branch:branch.trim()}),
                  ...(requirement.trim() && {requirement_text:requirement.trim()}),
                })}>{t($ => $.demand.direct)}</Button></>
            ) : <>
            <label>{t($ => $.demand.techDoc)}<Input type="url" value={techDoc} onChange={e => setTechDoc(e.target.value)} /></label>
            <Button size="sm" disabled={!pmo.trim()} onClick={() => send("start", { entry: "direct", resource_id: resource, development: {pmo: pmo.trim(), branch, ...(techDoc.trim() && { tech_doc_url: techDoc.trim() })} })}>
              {t($ => $.demand.direct)}
            </Button>
            </>}
          </>
        ) : general ? <GeneralProgress item={d} allowed={allowed} send={send} /> : (
          <>
            <p className="break-all">{d.phase === "preparation" ? d.blocked_reason : d.status==="awaiting_user" && d.phase!=="materials" ? null : d.phase === "materials" && d.state.materials && d.status !== "blocked"
              ? d.status === "awaiting_user" ? t($ => $.demand.materialWaiting) : t($ => $.demand.materialCollecting)
              : <>{d.status} · {d.phase} · {d.run_id} {d.blocked_reason}</>}</p>
            {history}
            {d.preparation?.actual_directory && <p className="break-all">{d.preparation.actual_directory} · {d.preparation.actual_branch}</p>}
            {d.state.actual_directory && !d.preparation && <p className="break-all">{d.state.actual_directory} · {d.branch}</p>}
            {!inline && d.phase==="binding" && allowed && <>
              <p>{t($=>$.demand.unavailable)}</p>
              {targets.map(x=><label key={x.id}><input type="radio" name={issueId} checked={resource===x.id} onChange={()=>setResource(x.id)}/>{x.label}</label>)}
              <Button size="sm" onClick={()=>void retryResources()}>{t($=>$.demand.materialRecheck)}</Button>
              <Button size="sm" disabled={!resource} onClick={()=>send("start",{entry:"direct",resource_id:resource,development:{pmo:d.pmo,branch:d.branch,tech_doc_url:d.state.tech_doc_url}})}>{t($=>$.demand.resume)}</Button>
            </>}
            {!inline && d.workflow_version==="direct" && d.status!=="delivering" && (
              <details key={d.id} onToggle={event => setEditing(event.currentTarget.open)}>
                <summary className="cursor-pointer">{d.status==="released" ? t($=>$.demand.redevelop) : t($=>$.demand.editTarget)}</summary>
                {editing && <form onSubmit={event => {
                  event.preventDefault();
                  const data = new FormData(event.currentTarget);
                  send(d.status==="released" ? "redevelop" : "edit", {
                    entry:"direct", resource_id:chosen || d.resource_id || (targets.length===1 ? resource : ""),
                    development:{pmo:String(data.get("pmo")).trim(),branch:String(data.get("branch")),tech_doc_url:String(data.get("tech_doc_url")).trim()},
                  });
                }}>
                  <label>PMO<Input name="pmo" required defaultValue={d.pmo} /></label>
                  <label>{t($=>$.demand.branch)}<Input name="branch" defaultValue={d.branch===d.pmo ? "" : d.branch} /></label>
                  <label>{t($=>$.demand.techDoc)}<Input name="tech_doc_url" type="url" defaultValue={d.state.tech_doc_url} /></label>
                  {targets.length>1 && targets.map(x=><label key={x.id}><input type="radio" name="directory" checked={chosen===x.id} onChange={()=>setResource(x.id)}/>{x.label}</label>)}
                  <Button type="submit" size="sm">{d.status==="released" ? t($=>$.demand.redevelop) : t($=>$.demand.editTarget)}</Button>
                </form>}
              </details>
            )}
            {d.phase==="preparation" && <p role="status">{preparationMessage(d.blocked_reason || "", d.status)}</p>}
            {d.status === "blocked" && d.state.interaction && <p>{d.blocked_reason === "platform_configuration_changed" ? t($ => $.demand.configRecovery) : t($ => $.demand.workspaceRecovery)}</p>}
            {allowed && d.state.manual && d.state.config_digest && (
              <details>
                <summary>{t($ => $.demand.deliveryPreview)} · {d.branch}</summary>
                <p>{t($ => $.demand.policyPath)} · {d.state.constitution_source === "existing_untracked"
                  ? t($ => $.demand.policyLocal)
                  : d.state.constitution_source === "tracked"
                    ? t($ => $.demand.policyTracked)
                    : t($ => $.demand.policyAbsent)}</p>
                <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-all">{d.state.diff}</pre>
              </details>
            )}
            {d.receipt_pending && <p role="status">{t($ => $.demand.confirmChecking)}</p>}
            {!allowed&&d.status==="awaiting_user"&&userId!==d.actor_id&&<p>{t($=>$.demand.confirmOwner)}</p>}
            {d.status==="blocked"&&d.state.confirm_version===1&&["product","planning"].includes(d.phase)&&<p>{t($=>$.demand.confirmError)}</p>}
            {allowed && d.status === "materials_conflict" && <>
              <p>{t($ => $.demand.previous)} {d.state.old_issue} / {d.state.old_run}</p>
              <Button size="sm" onClick={() => send("resume", {choice:"reuse"})}>{t($ => $.demand.reuse)}</Button>
              <Button size="sm" onClick={() => send("resume", {choice:"fresh"})}>{t($ => $.demand.fresh)}</Button>
              <Button size="sm" onClick={() => send("cancel")}>{t($ => $.demand.cancel)}</Button>
            </>}
            {!inline && d.status === "blocked" && d.phase !== "deliver" && d.phase!=="binding" && <Button size="sm" onClick={() => send("resume")}>{t($ => $.demand.resume)}</Button>}
            {!inline && allowed && d.status === "awaiting_user" && d.state.question && (
              d.phase === "materials" && d.state.materials && !d.state.materials.handed_off ? <DemandMaterials key={d.state.question_id} state={d.state.materials} submit={input => send("decision", input)} /> :
                <DemandQuestion state={d.state} cancel={d.state.confirm_version===1&&["product","planning"].includes(d.phase)?()=>send("cancel",{question_id:d.state.question_id}):undefined} questionId={d.state.question_id} question={d.state.question} submit={input => send("decision", input)} />
            )}
            {!inline && allowed && !d.state.materials && d.run_id && d.phase === "materials" && ["blocked", "awaiting_user", "ready"].includes(d.status) && (
              <DemandSource key={d.revision} current={d.state.tech_doc_url} pmo={d.pmo} branch={d.branch}
                questionId={d.state.question_id} submit={input => send("decision", input)} />
            )}
            {(!inline || d.state.manual?.recorded) && allowed && !d.state.ui_session && d.state.manual && ["awaiting_user", "verifying", "deferred", "blocked"].includes(d.status) && <DemandApproval item={d} submit={input => send("decision", input)} />}
            {d.state.acceptance_result === "passed" && <p>{d.state.commit || t($ => $.demand.empty)}</p>}
          </>
        )}
        {change.isSuccess&&change.variables?.input&&"choice" in change.variables.input&&change.variables.input.choice==="feedback"&&<p role="status">{t($=>$.demand.confirmFeedbackSaved)}</p>}
        {change.isError && <p role="alert">{change.error.message}</p>}
      </fieldset>
    </details>
  );
}
