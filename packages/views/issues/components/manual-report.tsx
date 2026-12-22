"use client";
import { useState } from "react";
import type { Demand } from "@multica/core/issues";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Button } from "@multica/ui/components/ui/button";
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
  const totals = (items: typeof all) =>
    results.map((k) => (
      <td key={k}>{items.filter((a) => a.result === k).length}</td>
    ));
  const retry = item.blocked_reason === "commit_failed";
  return (
    <section className="space-y-2 break-words">
      <strong>
        {t(($) => $.demand.report)} · {item.branch} · {item.state.head}
      </strong>
      <table className="w-full text-left">
        <thead>
          <tr>
            <th>{t(($) => $.demand.statusPath)}</th>
            {results.map((k) => (
              <th key={k}>{t(($) => $.demand[k])}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {session.paths.map((p) => (
            <tr key={p.id}>
              <td>
                <label>
                  <Checkbox
                    disabled={p.assertions.every((a) => a.result === "passed")}
                    checked={selected.includes(p.id)}
                    onCheckedChange={(checked) =>
                      select(
                        checked
                          ? [...selected, p.id]
                          : selected.filter((id) => id !== p.id),
                      )
                    }
                  />{" "}
                  {p.name}
                </label>
              </td>
              {totals(p.assertions)}
            </tr>
          ))}
        </tbody>
        <tfoot>
          <tr>
            <th>{t(($) => $.demand.total)}</th>
            {totals(all)}
          </tr>
        </tfoot>
      </table>
      {session.paths.map(
        (p) =>
          p.assertions.some((a) => a.result !== "passed") && (
            <div key={p.id}>
              <strong>{p.name}</strong> · {p.steps.join(" → ")}
              {p.attachment && (
                <p>
                  {t(($) => $.demand.attachment)} · {p.attachment}
                </p>
              )}
              {p.assertions.map(
                (a, i) =>
                  a.result !== "passed" && (
                    <p key={a.id}>
                      #{i + 1}{" "}
                      {t(($) => $.demand[a.required ? "required" : "optional"])}{" "}
                      · {a.expected} → {a.actual || t(($) => $.demand.skipped)}{" "}
                      ({a.sources.join(", ")})
                    </p>
                  ),
              )}
            </div>
          ),
      )}
      {item.state.diff && (
        <pre className="max-h-80 overflow-auto whitespace-pre-wrap">
          {item.state.diff}
        </pre>
      )}
      {item.status === "blocked" ? (
        <Button
          size="sm"
          onClick={() => decide(retry ? "retry_commit" : "verify_commit")}
        >
          {t(($) => $.demand[retry ? "retryCommit" : "verifyCommit"])}
        </Button>
      ) : (
        <>
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              variant="outline"
              disabled={!failures.length}
              onClick={() => decide("repair")}
            >
              {t(($) => $.demand.fix)}
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={!selected.length}
              onClick={() => decide("retest", { selected })}
            >
              {t(($) => $.demand.retest)}
            </Button>
            {!item.state.interaction&&<Button
              size="sm"
              disabled={blocked || !session.report_digest}
              onClick={() => decide("accept_commit")}
            >
              {item.state.diff
                ? t(($) => $.demand.accept)
                : t(($) => $.demand.acceptEmpty)}
            </Button>}
          </div>
          {!failures.length && <p>{t(($) => $.demand.noFailure)}</p>}
          {!selected.length && <p>{t(($) => $.demand.choose)}</p>}
          {blocked && (
            <p>
              {t(($) => $.demand.cannot)} · {t(($) => $.demand.failed)}{" "}
              {failures.length} · {t(($) => $.demand.required)} {missing.length}
            </p>
          )}
        </>
      )}
    </section>
  );
}
