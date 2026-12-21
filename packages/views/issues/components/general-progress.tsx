import type { Demand, DemandInput } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { DemandQuestion } from "./demand-question";
import { GeneralSelfTest } from "./general-self-test";

type Props = {
  item: Demand;
  allowed: boolean;
  send: (op: "decision" | "resume" | "cancel", input?: DemandInput) => void;
};

export function GeneralProgress({item,allowed,send}: Props) {
  const { t } = useT("issues");
  const { state, status, phase } = item;
  const info = state.general;
  if (!info) return <p role="alert">{t($ => $.demand.unknownStage)}</p>;
  const selfTest = phase === "self_test" && status === "awaiting_user";
  const statusLabel = new Map([
    ["preparing", t($ => $.inline_run.starting)],
    ["active", phase === "review" ? t($ => $.status.in_review) : t($ => $.status.in_progress)],
    ["awaiting_user", selfTest ? t($ => $.demand.selfTest) : t($ => $.status.awaiting_confirmation)],
    ["waiting_metrics", t($ => $.demand.waitingMetrics)],
    ["verifying", t($ => $.demand.verifying)],
    ["released", state.acceptance_result === "cancelled" ? t($ => $.status.cancelled) : t($ => $.status.done)],
    ["cancelled", t($ => $.status.cancelled)],
    ["blocked", t($ => $.status.blocked)],
  ]).get(status) ?? t($ => $.demand.unknownStage);
  const roles = new Map([
    ["product", t($ => $.demand.product)],
    ["planning", t($ => $.demand.planning)],
    ["develop", t($ => $.demand.developer)],
    ["review", t($ => $.demand.reviewer)],
    ["self_test", t($ => $.demand.selfTest)],
    ["recheck", t($ => $.demand.verifying)],
    ["confirm", t($ => $.demand.verifying)],
  ]);
  const current = info.verdict === "PASS" && item.run_id && state.candidate_tree && info.report_digest;
  return (
    <div className="space-y-2 whitespace-pre-wrap break-words">
      <p className="font-medium">{statusLabel} {roles.get(phase)}</p>
      {info.summary && <p>{info.summary}</p>}
      {info.next && info.next !== phase && <p>{t($ => $.demand.next)} · {roles.get(info.next) ?? info.next}</p>}
      {info.history.map((step,index) => (
        index === info.history.length - 1 && step.summary === info.summary ? null :
          <p key={index}>{roles.get(step.phase) ?? step.phase} · {step.summary}</p>
      ))}
      {info.evidence.map((row,index) => (
        <div className="rounded-md border p-2" key={index}>
          <p className="font-medium">{row.acceptance_id} · {row.task_id} · {row.result}</p>
          <p>{row.detail}</p>
        </div>
      ))}
      {info.unverified && <p>{t($ => $.demand.unverified)} · {info.unverified}</p>}
      {info.risks && <p>{t($ => $.demand.risks)} · {info.risks}</p>}
      {info.verdict && info.review && <p>{info.verdict} · {info.review}</p>}
      {info.feedback && (!info.verdict || info.feedback !== info.review) && <p>{info.feedback}</p>}
      {info.timing_incomplete && <p>{t($ => $.demand.timing)}</p>}
      {item.blocked_reason && <p role="alert">{item.blocked_reason === "candidate_changed" ? t($ => $.demand.candidateChanged) : item.blocked_reason}</p>}
      {allowed && status === "blocked" && <Button size="sm" onClick={() => send("resume")}>{t($ => $.demand.resume)}</Button>}
      {allowed && phase === "product" && status === "awaiting_user" && state.question && (
        <DemandQuestion questionId={state.question_id} question={state.question}
          submit={input => send("decision",input)} />
      )}
      {allowed && selfTest && (current ? (
        <GeneralSelfTest key={item.revision} submit={input => send("decision", {
          ...input, round:item.round, candidate_tree:state.candidate_tree, report_digest:info.report_digest,
        })} />
      ) : <p role="alert">{t($ => $.demand.unknownStage)}</p>)}
      {allowed && ["blocked","awaiting_user"].includes(status) && (
        <Button size="sm" variant="ghost" onClick={() => send("cancel")}>{t($ => $.demand.stop)}</Button>
      )}
    </div>
  );
}
