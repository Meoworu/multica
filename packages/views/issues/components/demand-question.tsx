import { toast } from "sonner";
import { copyText } from "@multica/ui/lib/clipboard";
import { QuestionChoices } from "./agent-question-card";
import { useRef, useState } from "react";
import type { DemandInput, Demand } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

export function initialQuestionTarget(
  targets: string[] | undefined,
  hash: string,
) {
  if (!hash || hash === "demand-question") return targets?.[0];
  return targets?.find((id) => id === hash);
}

export function demandQuestionTarget(
  status: string,
  questionId: string,
  runId: string,
  manual?: { stage: string; round: number },
) {
  if (status === "awaiting_user" && questionId)
    return "demand-question-" + questionId;
  if (
    runId &&
    manual &&
    ["awaiting_user", "verifying", "deferred"].includes(status) &&
    ["choice", "environment", "paused", "path", "report", "deferred"].includes(
      manual.stage,
    )
  ) {
    return `demand-question-manual-${runId}-${manual.round}-${manual.stage}`;
  }
  return undefined;
}

interface QuestionProps {
  questionId: string;
  question: string;
  submit: (input: DemandInput) => void;
  nested?: boolean;
  state?: Pick<Demand["state"], "confirmation" | "decisions">;
  cancel?: () => void;
}

export function DemandQuestion(props: QuestionProps) {
  return (
    <Answer
      key={
        props.questionId + (props.state?.confirmation?.question_digest ?? "")
      }
      {...props}
    />
  );
}

export function QuestionText({ text }: { text: string }) {
  const { t } = useT("issues");
  // Local workbench blocks new windows and exposes no external navigation IPC.
  const desktop = (
    window as Window & { desktopAPI?: { openExternal?: unknown } }
  ).desktopAPI;
  const copy = async (url: string) => {
    if (await copyText(url)) toast.success(t(($) => $.detail.link_copied));
    else toast.error(t(($) => $.detail.link_copy_failed));
  };
  return text
    .split(
      /(https:\/\/(?:zhuque\.corp\.qunar\.com|(?:[a-z0-9-]+\.)*feishu\.cn)\/[^\s，。！？、；（）<>"']+)/gi,
    )
    .map((part, index) =>
      index % 2 === 0 ? (
        part
      ) : desktop && !desktop.openExternal ? (
        <button
          type="button"
          key={index}
          className="break-all text-left underline"
          onClick={() => void copy(part)}
        >
          {t(($) => $.deliverables.copy_link)} {part}
        </button>
      ) : (
        <a
          key={index}
          className="underline"
          href={part}
          target="_blank"
          rel="noopener noreferrer"
        >
          {part}
        </a>
      ),
    );
}

function Answer({
  questionId,
  question,
  submit,
  nested,
  state,
  cancel,
}: QuestionProps) {
  const { t } = useT("issues");
  const lastReply = useRef({ body: "", id: "" });
  const structured = state?.confirmation?.questions;
  const analysis = state?.confirmation?.analysis;
  const pending =
    analysis?.findings.filter((f) => !state?.decisions?.[f.id]) ?? [];
  const needsFix =
    analysis?.gate_passed === false &&
    !analysis.findings.some((f) => state?.decisions?.[f.id] === "fix");
  const group = pending.slice(0, 4);
  const [draft, setDraft] = useState({ note: "", id: "" });
  return (
    <div
      className="min-w-0 space-y-3"
      id={nested ? undefined : "demand-question"}
    >
      <div
        className="whitespace-pre-wrap break-words font-medium"
        id="demand-question-text"
      >
        <QuestionText text={question} />
      </div>
      {structured && (
        <QuestionChoices
          question={{ questions: structured }}
          onSubmit={(answers) => {
            const body = JSON.stringify(answers);
            if (body !== lastReply.current.body)
              lastReply.current = { body, id: crypto.randomUUID() };
            submit({
              choice: "answer",
              answers,
              question_id: questionId,
              question_digest: state?.confirmation?.question_digest ?? "",
              reply_id: lastReply.current.id,
            });
          }}
        />
      )}
      {analysis && (
        <>
          {analysis.gate_passed === false && (
            <p role="alert" className="break-words">
              {analysis.gate_reason} {t(($) => $.demand.confirmGateFailed)}
            </p>
          )}
          <p>{t(($) => $.demand.confirmPending, { count: pending.length })}</p>
          {analysis.findings
            .filter((f) => state?.decisions?.[f.id])
            .map((f) => (
              <p key={f.id}>
                {f.id} ·{" "}
                {state?.decisions?.[f.id] === "fix"
                  ? t(($) => $.demand.confirmFix)
                  : t(($) => $.demand.confirmIgnore)}
              </p>
            ))}
          {group.length > 0 && (
            <QuestionChoices
              key={JSON.stringify([
                analysis.artifact_digest,
                analysis.findings_digest,
                group.map((f) => f.id),
              ])}
              question={{
                questions: group.map((f) => ({
                  id: f.id,
                  title: f.id + " · " + f.level + " · " + f.location,
                  description: f.impact + " · " + f.suggestion,
                  type: "single",
                  allow_other: false,
                  options: [
                    { id: "fix", label: t(($) => $.demand.confirmFix) },
                    { id: "ignore", label: t(($) => $.demand.confirmIgnore) },
                  ],
                })),
              }}
              canSubmit={(answers) =>
                !needsFix ||
                pending.length > group.length ||
                answers.some((a) => a.option_ids[0] === "fix")
              }
              onSubmit={(answers) => {
                const decisions = answers.map((a) => ({
                  finding_id: a.question_id,
                  action: a.option_ids[0]!,
                }));
                const body = JSON.stringify([
                  analysis.artifact_digest,
                  analysis.findings_digest,
                  decisions,
                ]);
                if (lastReply.current.body !== body)
                  lastReply.current = { body, id: crypto.randomUUID() };
                submit({
                  choice: "resolve_analysis",
                  question_id: questionId,
                  artifact_digest: analysis.artifact_digest,
                  findings_digest: analysis.findings_digest,
                  reply_id: lastReply.current.id,
                  decisions,
                });
              }}
            />
          )}
        </>
      )}
      {((!analysis && !structured) || cancel) && (
        <Input
          placeholder={
            analysis || structured
              ? t(($) => $.demand.supplementNote)
              : undefined
          }
          aria-labelledby="demand-question-text"
          value={draft.note}
          maxLength={8192}
          onChange={(e) =>
            setDraft({ note: e.target.value, id: crypto.randomUUID() })
          }
        />
      )}
      {!analysis && !structured && (
        <Button
          size="sm"
          disabled={!draft.note.trim() || !questionId}
          onClick={() =>
            submit({
              choice: "answer",
              note: draft.note.trim(),
              question_id: questionId,
              reply_id: draft.id,
            })
          }
        >
          {t(($) => $.demand.replyHere)}
        </Button>
      )}
      {cancel && (
        <div className="flex flex-wrap gap-2">
          <Button
            size="sm"
            variant="outline"
            onClick={() =>
              submit({
                choice: "feedback",
                question_id: questionId,
                note: draft.note.trim(),
              })
            }
          >
            {t(($) => $.demand.confirmFeedback)}
          </Button>
          <Button
            size="sm"
            variant="outline"
            onClick={() => {
              if (window.confirm(t(($) => $.demand.confirmCancel))) cancel();
            }}
          >
            {t(($) => $.demand.cancel)}
          </Button>
        </div>
      )}
    </div>
  );
}

interface SourceProps {
  current: string;
  pmo: string;
  branch: string;
  questionId: string;
  submit: (input: DemandInput) => void;
}

export function DemandSource({
  current,
  pmo,
  branch,
  questionId,
  submit,
}: SourceProps) {
  const { t } = useT("issues");
  const [edit, setEdit] = useState({ url: "", replyId: "" });
  const [withdrawId] = useState(() => crypto.randomUUID());
  const url = edit.url.trim();
  return (
    <details>
      <summary className="cursor-pointer break-all">
        {t(($) => $.demand.techDoc)} {current}
      </summary>
      <Input
        type="url"
        aria-label={t(($) => $.demand.techDoc)}
        value={edit.url}
        onChange={(e) =>
          setEdit({ url: e.target.value, replyId: crypto.randomUUID() })
        }
      />
      <Button
        size="sm"
        disabled={!url || url === current}
        onClick={() =>
          submit({
            choice: "replace_tech_doc",
            reply_id: edit.replyId,
            question_id: questionId,
            development: { pmo, branch, tech_doc_url: url },
          })
        }
      >
        {t(($) => $.demand.replaceTechDoc)}
      </Button>
      {current && (
        <Button
          size="sm"
          variant="outline"
          onClick={() =>
            submit({
              choice: "withdraw_tech_doc",
              reply_id: withdrawId,
              question_id: questionId,
            })
          }
        >
          {t(($) => $.demand.withdrawTechDoc)}
        </Button>
      )}
    </details>
  );
}
