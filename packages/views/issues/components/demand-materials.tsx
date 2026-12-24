import { useState } from "react";
import type {
  DemandInput,
  MaterialChange,
  MaterialState,
  MaterialSource,
} from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";
import { DemandQuestion, QuestionText } from "./demand-question";

import { materialURL } from "@multica/core/issues/material-url";
type Kind = MaterialSource["type"];
const kinds = ["prd", "ui", "tech-doc"] as const;
type Entry = { url?: string; status: string; reason?: string };

function materialRows({ input, basis }: MaterialState) {
  return kinds.map((kind) => {
    const entries = new Map<string, Entry>();
    const sources = input.sources.filter((s) => s.type === kind);
    function add(id: string, raw: string, status: string, reason?: string) {
      const url = materialURL(raw, kind);
      // A single UI source produces multiple module files. Query order can differ.
      const key =
        url && kind === "ui" ? new URL(url).searchParams : (url ?? id);
      if (typeof key !== "string") key.sort();
      entries.set(key.toString(), { url, status, reason });
    }
    for (const s of sources) add(s.id, s.url, "missing");
    for (const item of [
      ...(basis?.missing ?? []),
      ...(basis?.materials ?? []),
    ]) {
      if (item.type !== kind) continue;
      const id =
        kind === "ui"
          ? item.source_id.replace(/:[^:]+:[^:]+$/, "")
          : item.source_id;
      const source = sources.find((s) => s.id === id);
      const ready = item.status === "ready";
      add(
        id,
        source?.url ?? item.source,
        ready ? "ready" : (item.acquisition_state ?? "missing"),
        ready ? undefined : item.reason,
      );
    }
    return { kind, items: [...entries.values()] };
  });
}

export function DemandMaterials({
  state,
  submit,
}: {
  state: MaterialState;
  submit: (input: DemandInput) => void;
}) {
  const { t } = useT("issues");
  const [choice, setChoice] = useState("");
  const [kind, setKind] = useState<Kind | "text">();
  const [expanded, setExpanded] = useState(false);
  const [replaceSource, setReplaceSource] = useState("");
  const [replaceText, setReplaceText] = useState(false);
  const [draft, setDraft] = useState(() => ({
    text: "",
    url: "",
    id: crypto.randomUUID(),
  }));
  const [ids] = useState(
    () =>
      new Map(
        [
          ...state.input.sources.map((s) => "remove:" + s.id),
          ...(state.question?.available_actions ?? []),
        ].map((key) => [key, crypto.randomUUID()]),
      ),
  );
  const { basis, question: q, wait, input } = state;
  if (!q || state.handed_off) return null;
  const base = {
    question_id: q.question_id,
    expected_source_revision: q.source_revision,
  };
  const allowed = (action: string) => q.available_actions.includes(action);
  const supplement = allowed("supplement_materials");
  const review =
    q.kind === "materials-review" &&
    basis?.has_basis &&
    basis.source_revision === q.source_revision &&
    q.source_revision === input.source_revision &&
    basis.basis_digest === q.basis_digest &&
    allowed("confirm_materials");
  const rows = materialRows(state);
  const designs = rows.find((row) => row.kind === "ui")!.items;
  const ready = designs.some((x) => x.status === "ready");
  const pending = designs.some((x) => x.status === "pending-save" && x.url);
  const recovery =
    (wait && wait.reason !== "ui-save") ||
    [
      "feishu-auth",
      "feishu-account",
      "feishu-permission",
      "materials-conflict",
    ].includes(q.kind) ||
    allowed("recheck_auth") ||
    allowed("recheck_conflict");
  const interactive = input.interaction && basis;
  const retry =
    allowed("retry_ui") &&
    designs.some((x) => ["empty", "lookup-error"].includes(x.status));
  const ask = interactive && !ready && !pending && !recovery;
  const labels = {
    prd: "PRD",
    ui: t(($) => $.demand.uiLabel),
    "tech-doc": t(($) => $.demand.docLabel),
    text: t(($) => $.demand.materialRequirement),
  };
  const options = [
    ...(review ? [{ id: "none", label: t(($) => $.demand.noUI) }] : []),
    ...(supplement ? [{ id: "add", label: t(($) => $.demand.addChoice) }] : []),
    ...(retry ? [{ id: "retry", label: t(($) => $.demand.retryChoice) }] : []),
  ];
  const selected = options.length === 1 ? options[0]?.id : choice;
  function edit(next?: Kind | "text", source?: MaterialSource) {
    setExpanded(!!next);
    setKind(next);
    setChoice(next === "ui" && ask ? "add" : "");
    setReplaceSource(source?.id ?? "");
    setReplaceText(false);
    setDraft({ text: "", url: source?.url ?? "", id: crypto.randomUUID() });
  }
  const action = (
    choice: MaterialChange["choice"],
    label: string,
    primary = false,
  ) => (
    <Button
      size="sm"
      variant={primary ? "default" : "outline"}
      onClick={() =>
        submit({
          ...base,
          choice,
          reply_id: ids.get(choice)!,
          ...(choice === "confirm_materials" && {
            basis_digest: q.basis_digest,
            ...(input.interaction &&
              !ready && { ui_disposition: "none" as const }),
          }),
        })
      }
    >
      {label}
    </Button>
  );
  const status = (s: string) => {
    switch (s) {
      case "ready":
        return t(($) => $.demand.readySource);
      case "pending-save":
        return t(($) => $.demand.pendingSave);
      case "permission-denied":
        return t(($) => $.demand.accessDenied);
      case "lookup-error":
      case "read-error":
        return t(($) => $.demand.lookupError);
      default:
        return t(($) => $.demand.missingSource);
    }
  };
  const link = (x: Entry) =>
    x.url && (
      <a
        className="underline"
        href={x.url}
        target="_blank"
        rel="noopener noreferrer"
      >
        {x.status === "pending-save"
          ? t(($) => $.demand.openZhuque)
          : t(($) => $.demand.viewMaterial)}{" "}
        <span aria-hidden>↗</span>
      </a>
    );
  return (
    <div className="space-y-2" id="demand-question">
      {basis ? (
        <>
          <strong>
            {t(($) => $.demand.materialTitle)} · {input.pmo}
          </strong>
          {rows.map(({ kind: type, items }) => {
            const first = items[0];
            const acquired = items.some((x) => x.status === "ready");
            const partial = acquired && items.some((x) => x.status !== "ready");
            const label = partial
              ? t(($) => $.demand.partialSource)
              : !first && type === "tech-doc"
                ? t(($) => $.demand.notProvided)
                : status(
                    items.find((x) => x.status === "pending-save")?.status ??
                      first?.status ??
                      "missing",
                  );
            return (
              <div key={type} className="grid grid-cols-3 items-start gap-1">
                <span>{labels[type]}</span>
                <span
                  className={
                    label === t(($) => $.demand.pendingSave)
                      ? "text-warning"
                      : undefined
                  }
                >
                  {label}
                </span>
                <div>
                  {items.length > 1 ? (
                    <details>
                      <summary>
                        {t(($) => $.demand.viewMany, { total: items.length })}
                      </summary>
                      {items.map((item, i) => (
                        <div key={item.url ?? i} className="break-all">
                          {i + 1}. {status(item.status)} {link(item)} {item.url}{" "}
                          {item.reason}
                        </div>
                      ))}
                    </details>
                  ) : (
                    first &&
                    (acquired || first.status === "pending-save") &&
                    link(first)
                  )}
                  {supplement &&
                    (!first?.url ||
                      (!acquired &&
                        !items.some(
                          (x) => x.status === "pending-save" && x.url,
                        ))) && (
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => edit(type)}
                      >
                        {type === "ui"
                          ? t(($) => $.demand.addZhuque)
                          : t(($) => $.demand.addLink)}
                      </Button>
                    )}
                </div>
                {items.length === 1 &&
                  first?.reason &&
                  first.status !== "pending-save" &&
                  first.status !== "empty" && (
                    <div className="col-span-3 break-words text-muted-foreground">
                      {first.reason}
                    </div>
                  )}
              </div>
            );
          })}
          {basis.requirement_text && (
            <details>
              <summary>{labels.text}</summary>
              {basis.requirement_text}
            </details>
          )}
          {!basis.has_basis && <p>{t(($) => $.demand.noBasis)}</p>}
        </>
      ) : (
        <QuestionText text={q.display} />
      )}
      {basis && (!interactive || recovery) && (
        <QuestionText text={wait?.message ?? q.display} />
      )}
      {allowed("resend_auth") &&
        action(
          "resend_auth",
          t(($) => $.demand.materialResendAuth),
        )}
      {allowed("recheck_auth") &&
        action(
          "recheck_auth",
          t(($) => $.demand.materialAuthorized),
        )}
      {allowed("recheck_conflict") &&
        action(
          "recheck_conflict",
          t(($) => $.demand.materialRecheck),
        )}
      {(q.kind === "feishu-account" || wait?.reason === "feishu-account") &&
        allowed("answer") && (
          <DemandQuestion
            nested
            questionId={q.question_id}
            question={t(($) => $.demand.materialAccount)}
            submit={submit}
          />
        )}
      {!recovery && (
        <>
          {interactive && ready && review && (
            <p>{t(($) => $.demand.completeQuestion)}</p>
          )}
          {interactive && pending && !ready && (
            <p className="text-warning">{t(($) => $.demand.selectionHint)}</p>
          )}
          {review &&
            (!interactive || ready) &&
            action(
              "confirm_materials",
              interactive
                ? t(($) => $.demand.continueMaterials)
                : t(($) => $.demand.materialConfirm),
              true,
            )}
          {allowed("recheck_ui") &&
            (!interactive || (pending && wait?.reason === "ui-save")) &&
            action(
              "recheck_ui",
              t(($) => $.demand.materialSaved),
              !ready,
            )}
          {interactive &&
            pending &&
            !ready &&
            review &&
            action(
              "confirm_materials",
              t(($) => $.demand.skipUI),
            )}
          {ask && options.length > 1 && (
            <>
              <p>{t(($) => $.demand.needUI)}</p>
              {options.map((o) => (
                <label className="flex items-center gap-2" key={o.id}>
                  <input
                    type="radio"
                    name={q.question_id}
                    checked={choice === o.id}
                    onChange={() => {
                      edit(o.id === "add" ? "ui" : undefined);
                      setChoice(o.id);
                    }}
                  />
                  {o.label}
                </label>
              ))}
            </>
          )}
          {ask &&
            selected === "none" &&
            action(
              "confirm_materials",
              options.length === 1
                ? t(($) => $.demand.skipUI)
                : t(($) => $.demand.materialConfirm),
              true,
            )}
          {retry &&
            (!ask || selected === "retry") &&
            action(
              "retry_ui",
              t(($) => $.demand.retryUI),
              true,
            )}
        </>
      )}
      {supplement &&
        (!expanded ? (
          <Button size="sm" variant="outline" onClick={() => setExpanded(true)}>
            {t(($) => $.demand.materialSupplement)}
          </Button>
        ) : (
          <div className="space-y-2">
            <div className="flex flex-wrap gap-2">
              {([...kinds, "text"] as const).map((value) => (
                <label key={value} className="flex items-center gap-1">
                  <input
                    type="radio"
                    name={"kind-" + q.question_id}
                    checked={kind === value}
                    onChange={() => edit(value)}
                  />
                  {labels[value]}
                </label>
              ))}
            </div>
            {input.sources
              .filter((s) => s.type === kind)
              .map((s) => (
                <div
                  key={s.id}
                  className="flex flex-wrap items-center gap-2 break-all"
                >
                  {s.url}
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => edit(s.type, s)}
                  >
                    {t(($) => $.demand.materialReplace)}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() =>
                      submit({
                        ...base,
                        choice: "supplement_materials",
                        reply_id: ids.get("remove:" + s.id)!,
                        source_operation: "remove",
                        source_ids: [s.id],
                      })
                    }
                  >
                    {t(($) => $.demand.materialRemove)}
                  </Button>
                </div>
              ))}
            {kind === "text" ? (
              <>
                <label className="block">
                  {labels.text}
                  <Textarea
                    value={draft.text}
                    maxLength={8192}
                    onChange={(e) =>
                      setDraft({
                        ...draft,
                        text: e.target.value,
                        id: crypto.randomUUID(),
                      })
                    }
                  />
                </label>
                {input.requirement_text && (
                  <label className="flex items-center gap-1">
                    <Checkbox
                      checked={replaceText}
                      onCheckedChange={(checked) => {
                        setReplaceText(checked === true);
                        setDraft({ ...draft, id: crypto.randomUUID() });
                      }}
                    />
                    {t(($) => $.demand.materialReplaceText)}
                  </label>
                )}
              </>
            ) : (
              kind && (
                <label className="block">
                  {kind === "ui"
                    ? t(($) => $.demand.zhuqueURL)
                    : t(($) => $.demand.materialLink)}
                  <Input
                    type="url"
                    value={draft.url}
                    onChange={(e) =>
                      setDraft({
                        ...draft,
                        url: e.target.value,
                        id: crypto.randomUUID(),
                      })
                    }
                  />
                </label>
              )
            )}
            {kind && (
              <Button
                size="sm"
                disabled={
                  kind === "text"
                    ? !draft.text.trim() && !replaceText
                    : !draft.url.trim()
                }
                onClick={() =>
                  submit({
                    ...base,
                    choice: "supplement_materials",
                    reply_id: draft.id,
                    ...(kind === "text"
                      ? {
                          requirement_text: draft.text.trim(),
                          ...(replaceText && {
                            text_operation: "replace" as const,
                          }),
                        }
                      : {
                          sources: [
                            { type: kind, id: draft.id, url: draft.url.trim() },
                          ],
                          ...(replaceSource && {
                            source_operation: "replace" as const,
                            source_ids: [replaceSource],
                          }),
                        }),
                  })
                }
              >
                {replaceSource
                  ? t(($) => $.demand.materialReplace)
                  : t(($) => $.demand.fetchMaterials)}
              </Button>
            )}
            <Button size="sm" variant="ghost" onClick={() => edit()}>
              {t(($) => $.demand.cancel)}
            </Button>
          </div>
        ))}
    </div>
  );
}
