import { useState } from "react";
import type { DemandInput, MaterialState, MaterialSource } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";
import { DemandQuestion, QuestionText } from "./demand-question";

export function DemandMaterials({ state, submit }: { state: MaterialState; submit: (input: DemandInput) => void }) {
  const { t } = useT("issues");
  const [ids] = useState(() => Object.fromEntries(["confirm_materials", "recheck_auth", "resend_auth", "recheck_ui", "recheck_conflict"].map(action => [action, crypto.randomUUID()])));
  const [draft, setDraft] = useState({ text: "", url: "", id: crypto.randomUUID() });
  const [kind, setKind] = useState<MaterialSource["type"]>("tech-doc");
  const [replaceSource, setReplaceSource] = useState("");
  const [replaceText, setReplaceText] = useState(false);
  const [removeIds] = useState(() => Object.fromEntries(state.input.sources.map(source => [source.id, crypto.randomUUID()])));
  const q = state.question;
  if (!q || state.handed_off) return null;
  const base = { question_id: q.question_id, expected_source_revision: q.source_revision };
  const actions = q.available_actions;
  const rechecks = [
    { choice: "resend_auth", label: t($ => $.demand.materialResendAuth) },
    { choice: "recheck_auth", label: t($ => $.demand.materialAuthorized) },
    { choice: "recheck_ui", label: t($ => $.demand.materialSaved) },
    { choice: "recheck_conflict", label: t($ => $.demand.materialRecheck) },
  ];
  return <div className="space-y-2" id="demand-question">
    <div className="whitespace-pre-wrap break-words"><QuestionText text={q.display} /></div>
    {q.kind === "materials-review" && state.basis?.has_basis && state.basis.basis_digest === q.basis_digest && actions.includes("confirm_materials") &&
      <Button size="sm" onClick={() => submit({ ...base, choice: "confirm_materials", basis_digest: q.basis_digest, reply_id: ids.confirm_materials! })}>
        {t($ => $.demand.materialConfirm)}
      </Button>}
    {rechecks.filter(action => actions.includes(action.choice)).map(action => <Button key={action.choice} size="sm" variant="outline"
      onClick={() => submit({ ...base, choice: action.choice, reply_id: ids[action.choice]! })}>{action.label}</Button>)}
    {(q.kind === "feishu-account" || state.wait?.reason === "feishu-account") && actions.includes("answer") && <DemandQuestion nested questionId={q.question_id} question={t($ => $.demand.materialAccount)} submit={submit} />}
    {actions.includes("supplement_materials") && <div className="space-y-2">
      {state.input.sources.map(source => <div key={source.id} className="flex flex-wrap items-center gap-2 break-all">
        <QuestionText text={source.url} />
        <Button size="sm" variant="outline" onClick={() => { setReplaceSource(source.id); setKind(source.type); setDraft({ ...draft, url: source.url, id: crypto.randomUUID() }); }}>{t($ => $.demand.materialReplace)}</Button>
        <Button size="sm" variant="outline" onClick={() => submit({ ...base, choice: "supplement_materials", reply_id: removeIds[source.id]!, source_operation: "remove", source_ids: [source.id] })}>{t($ => $.demand.materialRemove)}</Button>
      </div>)}
      <label className="block">{t($ => $.demand.materialRequirement)}
        <Textarea value={draft.text} maxLength={8192} onChange={e => setDraft({ ...draft, text: e.target.value, id: crypto.randomUUID() })} />
      </label>
      {state.input.requirement_text && <label className="flex items-center gap-1"><Checkbox checked={replaceText} onCheckedChange={checked => { setReplaceText(checked === true); setDraft({ ...draft, id: crypto.randomUUID() }); }} />{t($ => $.demand.materialReplaceText)}</label>}
      <div className="flex flex-wrap gap-2">
        {(["tech-doc", "prd", "ui"] as const).map(value => <label key={value} className="flex items-center gap-1">
          <input type="radio" name={`material-kind-${q.question_id}`} checked={kind === value} onChange={() => { setKind(value); setDraft({ ...draft, id: crypto.randomUUID() }); }} />
          {value === "tech-doc" ? t($ => $.demand.techDoc) : value === "prd" ? "PRD" : "UI"}
        </label>)}
      </div>
      <label className="block">{t($ => $.demand.materialLink)}
        <Input type="url" value={draft.url} onChange={e => setDraft({ ...draft, url: e.target.value, id: crypto.randomUUID() })} />
      </label>
      <Button size="sm" variant="outline" disabled={(!draft.text.trim() && !draft.url.trim() && !replaceText) || (!!replaceSource && !draft.url.trim())} onClick={() => submit({
        ...base, choice: "supplement_materials", reply_id: draft.id,
        ...((draft.text.trim() || replaceText) && { requirement_text: draft.text.trim() }),
        ...(replaceText && { text_operation: "replace" }),
        ...(replaceSource && { source_operation: "replace", source_ids: [replaceSource] }),
        ...(draft.url.trim() && { sources: [{ id: draft.id, type: kind, url: draft.url.trim() }] }),
      })}>{replaceSource ? t($ => $.demand.materialReplace) : t($ => $.demand.materialSupplement)}</Button>
    </div>}
  </div>;
}
