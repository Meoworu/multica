import { TriangleAlert, Loader2 } from "@multica/ui/icons";
import { useContext, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { demandOptions, useCardDecision, useRetryQuestion, type DemandInput, type QuestionCard } from "@multica/core/issues";
import { useActorName } from "@multica/core/workspace/hooks";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { useLocalDaemonStatus } from "../../platform";
import { UISessionCard } from "./ui-session-card";
import { DemandApproval } from "./demand-approval";
import { DemandMaterials } from "./demand-materials";
import { DemandQuestion, DemandSource } from "./demand-question";

import { QuestionContext, type Scope } from "./question-context";

export function DiscussionHint(){
  const scope=useContext(QuestionContext);
  const {t}=useT("issues");
  return scope?.items.some(item=>item.can_answer) ? <p className="text-caption text-muted-foreground">{t($=>$.demand.discussion)}</p> : null;
}

// Preserve the mention and deep link as a fallback until the card is available.
export function CommentQuestion({id, children}:{id:string; children: ReactNode}){
  const scope=useContext(QuestionContext);
  const card=scope?.items.find(item=>item.comment_id===id);
  return scope && card && ["demand","binding","blocked","manual","ui"].includes(card.kind) ? <ManagedCard key={card.id} scope={scope} card={card}/> : children;
}

function FailureDetails({ reason, directory, title, binding }: {
  reason: string;
  directory?: string;
  title?: string;
  binding?: boolean;
}) {
  const { t } = useT("issues");
  function recoveryHint() {
    if (binding) return t($ => $.demand.unavailable);
    switch (reason) {
      case "platform_configuration_changed": return t($ => $.demand.configRecovery);
      case "candidate_changed": return t($ => $.demand.candidateChanged);
      case "branch_conflict": return t($ => $.demand.checkTarget);
      case "staged_changes":
      case "unverified_business_changes":
      case "local_edit_conflict": return t($ => $.demand.workspaceRecovery);
      default: return t($ => $.demand.confirmError);
    }
  }
  return <>
    <div className="flex items-start gap-2">
      <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
      <div className="min-w-0 space-y-1">
        {title && <p className="font-medium">{title}</p>}
        <p>{recoveryHint()}</p>
      </div>
    </div>
    {(reason || directory) && (
      <details className="rounded-md bg-muted/40 px-3 py-2 text-label text-muted-foreground">
        <summary className="cursor-pointer">{t($ => $.demand.confirmHistory)}</summary>
        {reason && <code className="mt-1 block">{reason}</code>}
        {directory && <p>{directory}</p>}
      </details>
    )}
  </>;
}

function ManagedCard({scope,card}:{scope:Scope;card:QuestionCard}) {
  const {ws,issue,user}=scope;
  const {t}=useT("issues");
  const {daemonId}=useLocalDaemonStatus();
  const query=useQuery({...demandOptions(ws,issue,user),enabled:!!user&&card.can_answer});
  const d=query.data;
  const change=useCardDecision(ws,issue);
  const retry=useRetryQuestion(ws,issue);
  const {getActorName}=useActorName();
  const send=(input:DemandInput,op:"decision"|"cancel"|"start"|"resume"="decision")=>{
    if (!d || change.isPending || !card.can_answer) return;
    const request_id="reply_id" in input && typeof input.reply_id==="string" ? input.reply_id : crypto.randomUUID();
    change.mutate({op,input:{...input,request_id,...(d.state.authorization_id&&{authorization_id:d.state.authorization_id}),revision:d.revision,demand_id:d.id,run_id:d.run_id,phase:d.phase}});
  };
  const x=card.execution;
  const replaced = card.kind === "blocked" && card.status === "replaced";
  const successor = scope.items.find(item => item.id === card.successor_id) ??
    (replaced && card.run_id ? scope.items.find(item => item.run_id === card.run_id &&
      item.subject_revision > card.subject_revision && item.can_answer && item.comment_id) : undefined);
  const reply=card.reply?.snapshot;
  const current=card.can_answer && d && d.actor_id===user && d.run_id===card.run_id && (card.kind==="demand"? d.state.question_id===card.question_id && d.status==="awaiting_user": d.revision===card.subject_revision) && (card.kind!=="demand"||d.can_answer!==false) && !d.state.upgrade_required;
  return <section id={"demand-question-"+(scope.items.find(q=>q.question_id===card.question_id)?.id===card.id?card.question_id:card.id)} tabIndex={-1} className="my-2 min-w-0 space-y-3 rounded-lg border border-border bg-background p-3 text-body [overflow-wrap:anywhere] focus-visible:ring-2 focus-visible:ring-ring">
    {current && d ? daemonId && d.daemon_id && daemonId!==d.daemon_id ? t($=>$.demand.confirmDevice) :
      <fieldset disabled={change.isPending||query.isError} className="min-w-0 space-y-3" aria-busy={change.isPending}>
        {card.kind==="ui" ? <UISessionCard key={card.id} item={d} card={card}/> : card.kind==="manual" ? <DemandApproval key={card.id} item={d} submit={send}/> :
        card.kind==="blocked"||card.kind==="binding" ? <>
          <FailureDetails
            title={`${d.pmo} · ${d.branch}`}
            reason={d.blocked_reason}
            directory={d.state.actual_directory}
            binding={card.kind === "binding"}
          />
          <div className="flex flex-wrap items-center gap-2 border-t border-border/60 pt-3">
            <Button size="sm" onClick={() => card.kind === "binding"
              ? send({entry:"direct",development:{pmo:d.pmo,branch:d.branch,tech_doc_url:d.state.tech_doc_url}},"start")
              : send({},"resume")}>
              {change.isPending && <Loader2 aria-hidden className="animate-spin motion-reduce:animate-none" />}
              {t($ => $.demand.resume)}
            </Button>
            {card.allowed_actions.includes("return_product") && <Button size="sm" variant="outline" onClick={()=>send({choice:"return_product"},"resume")}>{t($=>$.demand.returnProduct)}</Button>}
          </div>
        </> : d.phase==="materials" && d.state.materials ? <DemandMaterials key={card.id} state={d.state.materials} submit={send}/> :
          <DemandQuestion questionId={card.question_id} question={d.state.question} state={d.state} submit={send}
            cancel={d.state.confirm_version===1 && ["product","planning"].includes(d.phase)?()=>send({question_id:card.question_id},"cancel"):undefined}/>}
        {card.kind==="demand" && d.phase==="materials" && !d.state.materials && <DemandSource pmo={d.pmo} branch={d.branch} current={d.state.tech_doc_url} questionId={card.question_id} submit={send}/>}
        {card.kind === "demand" && <DiscussionHint/>}
      </fieldset> :
      <div className="space-y-1 text-label text-muted-foreground">
        {card.kind !== "blocked" && <p>{card.snapshot?.question}</p>}
        {card.status === "open" ? card.can_answer ? t($ => $.demand.confirmChecking) : t($ => $.demand.confirmOwner)
          : replaced ? t($ => $.demand.blockHandled) : !reply ? t($ => $.comment.question.inactive) : null}
        {card.kind === "blocked" && card.snapshot?.question && card.snapshot.question !== "execution_failed" &&
          <code className="block text-caption">{card.snapshot.question}</code>}
      </div>}
    {reply && <div role="status">
      <p>{t($=>$.demand.answerSaved)} · {reply.choice} {reply.note}</p>
      {reply.selected.length>0 && <p>{reply.selected.join(", ")}</p>}
      {reply.paths.map(path=><p key={path.path_id}>{path.path_id} · {path.choice} {path.reason}</p>)}
      {reply.answers.map(a=><p key={a.question_id}>{a.question_id} · {a.option_ids.join(", ")} {a.other} {a.supplement}</p>)}
      {x && <p>{getActorName("agent",x.target_agent)} · {x.status==="completed"?t($=>$.demand.stepDone):
        x.status==="unverified"?t($=>$.demand.stepUnverified):
        x.status==="failed"?t($=>$.demand.failed):x.status==="running"?t($=>$.demand.stepRunning):
        x.status==="cancelled"||x.status==="needs_input"?t($=>$.comment.question.inactive):
        x.reason==="predecessor"?t($=>$.demand.waitPrevious):x.reason==="resource"?t($=>$.demand.unavailable):
        x.reason==="offline"?t($=>$.demand.confirmDevice):t($=>$.demand.stepQueue)}</p>}
    </div>}
    {x?.status === "failed" && <FailureDetails reason={x.reason} />}
    {successor?.comment_id && <Button size="sm" onClick={()=>scope.jump(successor.comment_id)}>{t($=>$.demand.next)}</Button>}
    {x && card.retry_actions.includes("execution") && <Button size="sm" disabled={retry.isPending} onClick={()=>retry.mutate({id:card.id,input:{step:"execution",request_id:crypto.randomUUID(),attempt:x.attempt}})}>{t($=>$.demand.retry)}</Button>}
    {(change.error||retry.error||query.error) && <p role="alert" className="text-destructive">{(change.error??retry.error??query.error)?.message}</p>}
  </section>;
}
