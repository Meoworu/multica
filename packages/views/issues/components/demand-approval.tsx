"use client";

import type { Demand, DemandInput } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function DemandApproval({ item, submit }: { item: Demand; submit: (input: DemandInput) => void }) {
  const { t } = useT("issues");
  const s = item.state;
  if (item.phase !== "confirm" || item.status !== "awaiting_user" || !s.head || !s.candidate_tree || !item.run_id) return null;
  const decide = (choice: "approve" | "reject") => submit({
    choice, candidate_tree: s.candidate_tree, head: s.head,
  });
  return (
    <div className="space-y-2 break-all">
      <code>{item.branch} · {s.head}</code>
      {s.diff && <pre className="max-h-80 overflow-auto whitespace-pre-wrap">{s.diff}</pre>}
      <div className="flex flex-wrap gap-2">
        <Button size="sm" onClick={() => decide("approve")}>
          {s.diff ? t($ => $.demand.accept) : t($ => $.demand.acceptEmpty)}
        </Button>
        <Button size="sm" variant="outline" onClick={() => decide("reject")}>{t($ => $.demand.repair)}</Button>
      </div>
    </div>
  );
}
