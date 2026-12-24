import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useCallback, useEffect, useRef, useState } from "react";
import { uploadManualImage, type Demand } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";
import type { Manual, Decide } from "./demand-approval";

type Row = NonNullable<Manual["draft"]>[number];
type Entry = NonNullable<Row["exceptions"]>[number];
type Path = Manual["paths"][number];

// The server omits empty optional fields and returns keys in schema order.
function serialize(rows: Row[]) {
  return JSON.stringify(
    rows.map((row) => [
      row.path_id,
      row.choice,
      row.reason ?? "",
      !!row.remaining_passed,
      (row.exceptions ?? []).map((e) => [
        e.assertion_id,
        e.result,
        e.actual,
        e.attachment_ids ?? [],
      ]),
    ]),
  );
}

function Reason({
  value,
  change,
  failed = false,
}: {
  value: string;
  change: (value: string) => void;
  failed?: boolean;
}) {
  const { t } = useT("issues");
  const options = failed
    ? [t(($) => $.demand.noResponse), t(($) => $.demand.wrongResult)]
    : [t(($) => $.demand.noEnvironment), t(($) => $.demand.noData)];
  return (
    <div className="space-y-1">
      <div className="flex flex-wrap gap-1">
        {options.map((label) => (
          <Button
            key={label}
            size="sm"
            variant="outline"
            onClick={() => change(value.trim() ? value + " · " + label : label)}
          >
            {label}
          </Button>
        ))}
      </div>
      <Input
        aria-label={t(($) => $.demand.batchActual)}
        placeholder={t(($) => $.demand.batchActual)}
        value={value}
        onChange={(e) => change(e.target.value)}
      />
    </div>
  );
}

function progress(p: Path, row: Row) {
  const exceptions = row.exceptions ?? [];
  const failed = exceptions.some((x) => x.result === "failed");
  const passed = new Set<string>();
  const remaining: string[] = [];

  for (const a of p.assertions) {
    const entry = exceptions.find((e) => e.assertion_id === a.id);
    const blocked = a.depends?.some((id) => !passed.has(id));
    if (row.choice !== "skip" && !blocked && !entry) {
      passed.add(a.id);
      remaining.push(a.expected);
    }
  }
  const complete =
    row.choice === "pass" ||
    (row.choice === "skip"
      ? !!row.reason?.trim()
      : !!row.choice &&
        exceptions.length > 0 &&
        (row.choice === "fail") === failed &&
        exceptions.every((x) => x.actual.trim()) &&
        (!remaining.length || row.remaining_passed));
  return { complete, remaining };
}

export function ManualBatch({
  item,
  session,
  decide,
}: {
  item: Demand;
  session: Manual;
  decide: Decide;
}) {
  const { t } = useT("issues");
  const pending = session.paths.filter((p) => session.pending.includes(p.id));
  const serverRows = pending.map(
    (p) =>
      session.draft?.find((r) => r.path_id === p.id) ?? {
        path_id: p.id,
        choice: "" as const,
      },
  );
  const [rows, setRows] = useState<Row[]>(serverRows);
  const [revision, setRevision] = useState(session.draft_revision ?? 0);
  const [upload, setUpload] = useState("");
  const [sent, setSent] = useState("");
  const submitting = useRef(false);
  const current = session.draft_revision ?? 0;
  const payload = serialize(rows);
  const saved = serialize(serverRows);
  const dirty = payload !== saved;
  const conflict = revision !== current && dirty;
  const complete = pending.filter(
    (p, i) => progress(p, rows[i]!).complete,
  ).length;
  const save = useCallback(() => {
    if (conflict || !dirty) return;
    setSent(payload);
    decide("save_manual_draft", { draft_revision: revision, paths: rows });
  }, [conflict, dirty, decide, payload, revision, rows]);
  useEffect(() => {
    if (!dirty) {
      setRevision(current);
      setSent("");
      return;
    }
    if (conflict || sent === payload || upload) return;
    const id = setTimeout(save, 900);
    return () => clearTimeout(id);
  }, [conflict, current, dirty, payload, save, sent, upload]);
  function update(row: Row) {
    setSent("");
    setRows((old) => old.map((r) => (r.path_id === row.path_id ? row : r)));
  }
  return (
    <fieldset disabled={conflict || upload === "pending"} className="space-y-3">
      <p>
        {item.branch} · {complete}/{pending.length} ·{" "}
        {conflict
          ? t(($) => $.demand.batchConflict)
          : dirty
            ? t(($) => $.demand.batchPending)
            : t(($) => $.demand.batchSaved)}
      </p>
      {pending.map((p, i) => {
        const row = rows[i]!;
        const exceptions = row.exceptions ?? [];
        const { remaining } = progress(p, row);
        const edit = (id: string, next?: Entry) => {
          const rest = exceptions.filter((e) => e.assertion_id !== id);
          if (next) rest.push(next);
          update({ ...row, exceptions: rest, remaining_passed: false });
        };
        return (
          <fieldset key={p.id} className="space-y-1 border-t py-2">
            <legend>{p.name}</legend>
            <p>{p.precondition}</p>
            <p>{p.steps.join(" → ")}</p>
            <p>{p.assertions.map((a) => a.expected).join(" · ")}</p>
            {(["pass", "fail", "skip"] as const).map((choice) => (
              <label className="mr-3" key={choice}>
                <input
                  type="radio"
                  name={item.run_id + "-" + p.id}
                  checked={row.choice === choice}
                  onChange={() => update({ path_id: p.id, choice })}
                />
                {choice === "pass"
                  ? t(($) => $.demand.batchPass)
                  : choice === "fail"
                    ? t(($) => $.demand.batchFail)
                    : t(($) => $.demand.batchSkip)}
              </label>
            ))}
            <Button
              size="sm"
              variant="ghost"
              onClick={() => update({ path_id: p.id, choice: "partial" })}
            >
              {t(($) => $.demand.batchPartial)}
            </Button>
            {row.choice === "skip" && (
              <Reason
                value={row.reason ?? ""}
                change={(reason) => update({ ...row, reason })}
              />
            )}
            {(row.choice === "fail" || row.choice === "partial") && (
              <>
                {p.assertions.map((a) => {
                  const entry = exceptions.find((e) => e.assertion_id === a.id);
                  return (
                    <div key={a.id}>
                      <label>
                        {a.expected}
                        <select
                          value={entry?.result ?? ""}
                          onChange={(e) => {
                            const result = e.target.value;
                            edit(
                              a.id,
                              result === "failed" ||
                                result === "skipped" ||
                                result === "unverified"
                                ? { assertion_id: a.id, result, actual: "" }
                                : undefined,
                            );
                          }}
                        >
                          <option value="">—</option>
                          {row.choice === "fail" && (
                            <option value="failed">
                              {t(($) => $.demand.batchFail)}
                            </option>
                          )}
                          <option value="skipped">
                            {t(($) => $.demand.batchSkip)}
                          </option>
                          <option value="unverified">
                            {t(($) => $.demand.batchUnverified)}
                          </option>
                        </select>
                      </label>
                      {entry && (
                        <>
                          <Reason
                            value={entry.actual}
                            failed={entry.result === "failed"}
                            change={(actual) =>
                              edit(a.id, { ...entry, actual })
                            }
                          />
                          {entry.attachment_ids?.length ? (
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() =>
                                edit(a.id, {
                                  ...entry,
                                  attachment_ids: undefined,
                                })
                              }
                            >
                              {t(($) => $.demand.batchRemove)} ·{" "}
                              {t(($) => $.demand.batchImage)}
                            </Button>
                          ) : (
                            <input
                              aria-label={t(($) => $.demand.batchImage)}
                              type="file"
                              accept="image/*"
                              onChange={async (e) => {
                                const file = e.target.files?.[0];
                                if (!file) return;
                                e.target.value = "";
                                setUpload("pending");
                                try {
                                  const image = await uploadManualImage(
                                    item.issue_id,
                                    file,
                                  );
                                  edit(a.id, {
                                    ...entry,
                                    attachment_ids: [image.id],
                                  });
                                  setUpload("");
                                } catch {
                                  setUpload("error");
                                }
                              }}
                            />
                          )}
                        </>
                      )}
                    </div>
                  );
                })}
                {remaining.length > 0 && (
                  <label>
                    <Checkbox
                      checked={!!row.remaining_passed}
                      onCheckedChange={(value) =>
                        update({ ...row, remaining_passed: value === true })
                      }
                    />
                    {t(($) => $.demand.batchRemaining)} ·{" "}
                    {remaining.join(" · ")}
                  </label>
                )}
              </>
            )}
          </fieldset>
        );
      })}
      {upload === "error" && (
        <Button variant="outline" size="sm" onClick={() => setUpload("")}>
          {t(($) => $.demand.batchUploadError)}
        </Button>
      )}
      <details>
        <summary>
          {item.branch} · {item.state.candidate_tree}
        </summary>
        <pre className="whitespace-pre-wrap">{item.state.diff}</pre>
      </details>
      <Button
        size="sm"
        variant="outline"
        disabled={!dirty}
        onClick={() => save()}
      >
        {t(($) => $.demand.batchSave)}
      </Button>
      <Button
        size="sm"
        disabled={!!upload || !complete || complete !== pending.length}
        onClick={() => {
          if (submitting.current) return;
          setSent(payload);
          submitting.current = true;
          decide("submit_manual_batch", {
            paths: rows,
            draft_revision: revision,
            final_action: "report_only",
          });
          queueMicrotask(() => {
            submitting.current = false;
          });
        }}
      >
        {t(($) => $.demand.batchSend)}
      </Button>
    </fieldset>
  );
}
