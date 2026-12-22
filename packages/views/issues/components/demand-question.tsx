import { toast } from "sonner";
import { copyText } from "@multica/ui/lib/clipboard";
import { useState } from "react";
import type { DemandInput } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

interface QuestionProps {
  questionId: string;
  question: string;
  submit: (input: DemandInput) => void;
  nested?: boolean;
}

export function DemandQuestion(props: QuestionProps) {
  return <Answer key={props.questionId} {...props} />;
}

export function QuestionText({ text }: { text: string }) {
  const { t } = useT("issues");
  // Local workbench blocks new windows and exposes no external navigation IPC.
  const desktop = (window as Window & { desktopAPI?: { openExternal?: unknown } }).desktopAPI;
  const copy = async (url: string) => {
    if (await copyText(url)) toast.success(t($ => $.detail.link_copied));
    else toast.error(t($ => $.detail.link_copy_failed));
  };
  return text.split(/(https:\/\/(?:zhuque\.corp\.qunar\.com|(?:[a-z0-9-]+\.)*feishu\.cn)\/[^\s，。！？、；（）<>"']+)/gi)
    .map((part, index) => index % 2 === 0 ? part : desktop && !desktop.openExternal ? (
      <button type="button" key={index} className="break-all text-left underline" onClick={() => void copy(part)}>
        {t($ => $.deliverables.copy_link)} {part}
      </button>
    ) : (
      <a key={index} className="underline" href={part} target="_blank" rel="noopener noreferrer">
        {part}
      </a>
    ));
}

function Answer({ questionId, question, submit, nested }: QuestionProps) {
  const { t } = useT("issues");
  const [draft, setDraft] = useState({ note: "", id: "" });
  return (
    <div className="space-y-2" id={nested ? undefined : "demand-question"}>
      <div className="whitespace-pre-wrap break-words" id="demand-question-text">
        <QuestionText text={question} />
      </div>
      <Input
        aria-labelledby="demand-question-text"
        value={draft.note}
        maxLength={8192}
        onChange={e => setDraft({ note: e.target.value, id: crypto.randomUUID() })}
      />
      <Button size="sm" disabled={!draft.note.trim() || !questionId}
        onClick={() => submit({ choice: "answer", note: draft.note.trim(), question_id: questionId, reply_id: draft.id })}>
        {t($ => $.demand.replyHere)}
      </Button>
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

export function DemandSource({ current, pmo, branch, questionId, submit }: SourceProps) {
  const { t } = useT("issues");
  const [edit, setEdit] = useState({ url: "", replyId: "" });
  const [withdrawId] = useState(() => crypto.randomUUID());
  const url = edit.url.trim();
  return (
    <details>
      <summary className="cursor-pointer break-all">{t($ => $.demand.techDoc)} {current}</summary>
      <Input
        type="url"
        aria-label={t($ => $.demand.techDoc)}
        value={edit.url}
        onChange={e => setEdit({ url: e.target.value, replyId: crypto.randomUUID() })}
      />
      <Button size="sm" disabled={!url || url === current} onClick={() => submit({
        choice: "replace_tech_doc", reply_id: edit.replyId, question_id: questionId,
        development: { pmo, branch, tech_doc_url: url },
      })}>{t($ => $.demand.replaceTechDoc)}</Button>
      {current && <Button size="sm" variant="outline" onClick={() => submit({
        choice: "withdraw_tech_doc", reply_id: withdrawId, question_id: questionId,
      })}>{t($ => $.demand.withdrawTechDoc)}</Button>}
    </details>
  );
}
