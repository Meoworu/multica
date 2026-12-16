"use client";

import { useState } from "react";
import { canPublishDemand, type Demand, type DemandInput } from "@multica/core/issues";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function DemandApproval({ item, submit }: { item: Demand; submit: (input: DemandInput) => void }) {
  const { t } = useT("issues");
  const [include, setInclude] = useState(false);
  const s = item.state;
  const decide = (choice: string) => submit({
    choice, phase: item.phase, round: item.round, candidate_tree: s.candidate_tree,
    head: s.head, report_digest: s.report_digest, final_digest: s.final_digest,
    publish_scope: s.publish_scope, include_history: choice === "approve" && include,
  });
  if (s.needs_input) return <Button size="sm" onClick={() => decide("continue")}>{t($ => $.demand.continue)}</Button>;
  if (item.preview !== false) return null;
  if (item.phase === "implementation") {
    return <Button size="sm" onClick={() => decide("approve")}>{t($ => $.demand.implement)}</Button>;
  }
  if (item.phase !== "confirm" && item.phase !== "acceptance") return null;
  return (
    <div className="space-y-2 break-all">
      <p>{t($ => $.demand.candidate)} <code>{s.candidate_tree}</code></p>
      <p>{t($ => $.demand.report)} <code>{s.report_digest}</code> {s.acceptance_result}</p>
      {s.reconfirmed_commit && <p>SHA <code>{s.reconfirmed_commit}</code></p>}
      {item.phase === "acceptance" ? (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" onClick={() => decide("manual")}>{t($ => $.demand.manual)}</Button>
          <Button size="sm" variant="outline" onClick={() => decide("automation")}>{t($ => $.demand.ui)}</Button>
        </div>
      ) : (
        <>
          {!!s.history?.length && (
            <>
              <ul>{s.history.map(row => <li key={row.sha}><code>{row.sha}</code> · {row.author} · {row.title}</li>)}</ul>
              <label className="flex gap-2">
                <Checkbox checked={include} onCheckedChange={setInclude} />
                {t($ => $.demand.history)}
              </label>
            </>
          )}
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="outline" onClick={() => decide("repair")}>{t($ => $.demand.repair)}</Button>
            {s.acceptance === "automation" && <Button size="sm" variant="outline" onClick={() => decide("manual")}>{t($ => $.demand.manual)}</Button>}
            <Button size="sm" disabled={!canPublishDemand(item, include)} onClick={() => decide("approve")}>
              {t($ => $.demand.publish)} {item.remote}/{item.branch}
            </Button>
          </div>
        </>
      )}
    </div>
  );
}
