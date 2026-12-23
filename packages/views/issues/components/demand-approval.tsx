"use client";

import { useRef, useState } from "react";
import type { Demand, DemandInput } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";
import { ManualBatch } from "./manual-batch";
import { ManualReport } from "./manual-report";

export type Manual = NonNullable<Demand["state"]["manual"]>;
export type Decide = (choice: string, details?: DemandInput) => void;

function PathFeedback({
  session,
  decide,
}: {
  session: Manual;
  decide: Decide;
}) {
  const { t } = useT("issues");
  const [attachment, setAttachment] = useState("");
  const [note, setNote] = useState("");
  const index = session.paths.findIndex((p) => p.id === session.pending[0]);
  const path = session.paths[index];
  if (!path) return null;
  return (
    <div className="space-y-2 break-all">
      <strong>
        {t(($) => $.demand.statusPath)} {index + 1}/{session.paths.length} ·{" "}
        {path.name}
      </strong>
      <p>{path.precondition}</p>
      <p>{path.steps.join(" → ")}</p>
      <ol className="list-decimal pl-5">
        {path.assertions.map((a) => (
          <li key={a.id}>{a.expected}</li>
        ))}
      </ol>
      <label>
        {t(($) => $.demand.hint)}
        <Input value={note} onChange={(e) => setNote(e.target.value)} />
      </label>
      <details>
        <summary>{t(($) => $.demand.attachment)}</summary>
        <Input
          aria-label={t(($) => $.demand.attachment)}
          value={attachment}
          maxLength={2048}
          onChange={(e) => setAttachment(e.target.value)}
        />
      </details>
      <div className="flex flex-wrap gap-2">
        <Button
          size="sm"
          disabled={!!note.trim()}
          onClick={() => decide("pass_all", { attachment, path_id: path.id })}
        >
          {t(($) => $.demand.passAll)}
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={!note.trim()}
          onClick={() =>
            decide("exceptions", { attachment, path_id: path.id, note })
          }
        >
          {t(($) => $.demand.exceptions)}
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={!!note.trim()}
          onClick={() => decide("skip_path", { attachment, path_id: path.id })}
        >
          {t(($) => $.demand.skipPath)}
        </Button>
        <Button size="sm" variant="ghost" onClick={() => decide("pause")}>
          {t(($) => $.demand.pause)}
        </Button>
      </div>
    </div>
  );
}

export function DemandApproval({
  item,
  submit,
}: {
  item: Demand;
  submit: (input: DemandInput) => void;
}) {
  const { t } = useT("issues");
  const s = item.state;
  const m = s.manual;
  const lastReply = useRef<{payload:string;id:string} | null>(null);
  if (!m || !s.head || !s.candidate_tree || !item.run_id) return null;
  const decide: Decide = (choice, details = {}) => {
    const payload = JSON.stringify([item.run_id, item.revision, m.round, m.digest, choice, details]);
    if (lastReply.current?.payload !== payload) {
      lastReply.current = { payload, id: crypto.randomUUID() };
    }
    submit({
      choice,
      ...details,
      head: s.head,
      candidate_tree: s.candidate_tree,
      reply_id: lastReply.current.id,
      round: m.round,
      digest: m.digest,
      report_digest: m.report_digest,
    });
  };
  if (item.status === "blocked" && item.phase !== "deliver") return null;
  const ui=s.interaction && !s.ui_session && <Button variant="outline" size="sm" onClick={()=>decide("start_ui_test")}>{t($=>$.demand.uiStart)}</Button>;
  switch (m.stage) {
    case "choice":
      return (
        <div className="flex flex-wrap gap-2">
          {ui}
          <Button size="sm" onClick={() => decide("start_manual")}>
            {t(($) => $.demand.startTest)}
          </Button>
          <Button
            size="sm"
            variant="outline"
            onClick={() => decide("defer_self_test")}
          >
            {t(($) => $.demand.later)}
          </Button>
        </div>
      );
    case "deferred":
      return <><p>{t(($) => $.demand.deferred)}</p>{ui}<Button size="sm" onClick={()=>decide("start_manual")}>{t($=>$.demand.startTest)}</Button></>;
    case "environment":
    case "paused":
      return (
        <div className="space-y-2">
          {m.reason && <p>{m.reason}</p>}
          <ol>
            {m.paths.map((p) => (
              <li key={p.id}>
                {p.name} · {p.assertions.length}
              </li>
            ))}
          </ol>
          <strong>
            {t(($) => $.demand.total)}{" "}
            {m.paths.reduce((n, p) => n + p.assertions.length, 0)}{" "}
            {t(($) => $.demand.points)}
          </strong>
          <p>
            {m.stage === "paused"
              ? t(($) => $.demand.paused)
              : m.service
                ? t(($) => $.demand.connect)
                : t(($) => $.demand.setup)}
          </p>
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              onClick={() => decide("environment", { note: "connected" })}
            >
              {t(($) => $.demand.connected)}
            </Button>
            {!m.service && m.stage === "environment" && (
              <Button
                size="sm"
                variant="outline"
                onClick={() => decide("environment", { note: "started" })}
              >
                {t(($) => $.demand.startedOnly)}
              </Button>
            )}
            {m.stage !== "paused" && (
              <Button
                size="sm"
                variant="outline"
                onClick={() => decide("pause")}
              >
                {t(($) => $.demand.pause)}
              </Button>
            )}
          </div>
        </div>
      );
    case "path":
      if(s.interaction)return <ManualBatch key={item.run_id+":"+m.round+":"+m.digest} item={item} session={m} decide={decide}/>;
      return <PathFeedback key={m.pending[0]} session={m} decide={decide} />;
    case "report":
      return (
        <ManualReport
          key={m.report_digest}
          session={m}
          decide={decide}
          item={item}
        />
      );
    default:
      return <p>{t(($) => $.demand.unknownStage)}</p>;
  }
}
