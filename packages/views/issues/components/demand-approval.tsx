"use client";

import { useRef } from "react";
import type { Demand, DemandInput } from "@multica/core/issues";
import { ManualReport } from "./manual-report";

export type Manual = NonNullable<Demand["state"]["manual"]>;
export type Decide = (choice: string, details?: DemandInput) => void;

export function DemandApproval({
  item,
  submit,
}: {
  item: Demand;
  submit: (input: DemandInput) => void;
}) {
  const s = item.state;
  const m = s.manual;
  const lastReply = useRef<{ payload: string; id: string } | null>(null);
  if (!m || !s.head || !s.candidate_tree || !item.run_id) return null;
  const decide: Decide = (choice, details = {}) => {
    const payload = JSON.stringify([
      item.run_id,
      item.revision,
      m.round,
      m.digest,
      choice,
      details,
    ]);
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
  if (m.stage !== "report") return null;
  return <ManualReport key={m.report_digest} session={m} decide={decide} item={item} />;
}
