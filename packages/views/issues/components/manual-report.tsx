"use client";
import { useState } from "react";
import type { Demand } from "@multica/core/issues";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Button } from "@multica/ui/components/ui/button";
import ReactMarkdown from "react-markdown";
import { useT } from "../../i18n";
import type { Manual, Decide } from "./demand-approval";

export function ManualReport({
  session,
  decide,
  item,
}: {
  session: Manual;
  decide: Decide;
  item: Demand;
}) {
  const { t } = useT("issues");
  const [selected, select] = useState<string[]>([]);
  const results = ["passed", "failed", "skipped", "unverified"] as const;
  const all = session.paths.flatMap((p) => p.assertions);
  const failures = all.filter((a) => a.result === "failed");
  const missing = all.filter(
    (a) => a.required && a.result !== "passed" && a.result !== "failed",
  );
  const blocked =
    !!session.summary?.disabled.accept_commit ||
    !!failures.length ||
    !!missing.length ||
    !all.length;
  const labels: Record<string, string> = {
    record_only: t(($) => $.demand.recordOnly),
    resume_report: t(($) => $.demand.resumeReport),
    repair: t(($) => $.demand.fix),
    retest: t(($) => $.demand.retest),
    accept_commit: item.state.diff
      ? t(($) => $.demand.accept)
      : t(($) => $.demand.acceptEmpty),
    retry_commit: t(($) => $.demand.retryCommit),
    verify_commit: t(($) => $.demand.verifyCommit),
  };
  const actions = session.available_actions ?? [];
  const escape = (text: string) =>
    text
      .replace(/\s+/g, " ")
      .replace(/[^\p{L}\p{N} ]/gu, (c) => "&#" + c.codePointAt(0) + ";");
  const report = [
    "### " + t(($) => $.demand.report) + " · " + escape(item.branch),
    [item.state.head, item.state.candidate_tree, session.report_digest]
      .map((v) => escape(v ?? ""))
      .join(" · "),
    results
      .map(
        (k) =>
          t(($) => $.demand[k]) +
          " " +
          all.filter((a) => a.result === k).length,
      )
      .join(" · "),
    ...session.paths.flatMap((p) => [
      "#### " + escape(p.name),
      escape(p.steps.join(" → ")),
      ...(p.attachment ? [escape(p.attachment)] : []),
      p.assertions
        .map(
          (a) =>
            "- " +
            t(($) => $.demand[a.required ? "required" : "optional"]) +
            " · " +
            escape(a.expected) +
            " · **" +
            t(
              ($) =>
                $.demand[results.find((k) => k === a.result) ?? "unverified"],
            ) +
            "** " +
            escape(a.actual ?? "") +
            " " +
            escape(a.sources.join(", ")),
        )
        .join("\n"),
    ]),
  ].join("\n\n");
  return (
    <section className="space-y-2 break-words">
      <ReactMarkdown skipHtml>{report}</ReactMarkdown>
      {blocked && (
        <p>
          {t(($) => $.demand.cannot)} · {t(($) => $.demand.required)}{" "}
          {missing.length}
        </p>
      )}
      {item.state.diff && (
        <pre className="max-h-80 overflow-auto whitespace-pre-wrap">
          {item.state.diff}
        </pre>
      )}
      {actions.includes("retest") && (
        <fieldset>
          <legend>{t(($) => $.demand.choose)}</legend>
          {session.paths
            .filter((p) => p.assertions.some((a) => a.result !== "passed"))
            .map((p) => (
              <label className="flex items-center gap-2" key={p.id}>
                <Checkbox
                  checked={selected.includes(p.id)}
                  onCheckedChange={(checked) =>
                    select(
                      checked
                        ? [...selected, p.id]
                        : selected.filter((x) => x !== p.id),
                    )
                  }
                />
                {p.name}
              </label>
            ))}
        </fieldset>
      )}
      {session.report_digest && (
        <div className="flex flex-wrap gap-2">
          {actions.filter(id => labels[id] && (id !== "accept_commit" || !blocked)).map(id => (
            <Button key={id} size="sm" disabled={id === "retest" && !selected.length}
              onClick={() => decide(id, id === "retest" ? { selected } : {})}>
              {labels[id]}
            </Button>
          ))}
        </div>
      )}
    </section>
  );
}
