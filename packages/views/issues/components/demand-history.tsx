import { useEffect, useRef, useState } from "react";
import { confirmationHistory, reportConfirmationAccess } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

type AccessReason = "load_failed" | "no_device" | "device_mismatch";
type Props = { user: string; ws: string; issue: string; reason?: AccessReason };
type History = Awaited<ReturnType<typeof confirmationHistory>>;

// Keep only opaque IDs and an enum while offline, even if the panel unmounts.
const pending = new Map<string, Required<Props>>();

export function DemandHistory({ user, ws, issue, reason }: Props) {
  const { t } = useT("issues");
  const [items, setItems] = useState<History>([]);
  const [failed, setFailed] = useState(false);
  const [more, setMore] = useState(false);
  const generation = useRef(0);

  useEffect(() => {
    if (reason) {
      if (pending.size >= 100) pending.delete(pending.keys().next().value!);
      pending.set(crypto.randomUUID(), { user, ws, issue, reason });
    }
    function flush() {
      for (const [id, item] of pending) {
        if (item.user !== user || item.ws !== ws || item.issue !== issue) continue;
        void reportConfirmationAccess(ws, issue, item.reason, id)
          .then(() => pending.delete(id))
          .catch(() => { /* Retry the same event ID on reconnect. */ });
      }
    }
    if (navigator.onLine) flush();
    window.addEventListener("online", flush);
    return () => window.removeEventListener("online", flush);
  }, [user, ws, issue, reason]);

  async function load(before?: number) {
    const request = ++generation.current;
    try {
      const page = await confirmationHistory(ws, issue, before);
      if (generation.current !== request) return;
      setItems(prev => before ? [...prev, ...page] : page);
      setMore(page.length === 50);
      setFailed(false);
    } catch {
      if (generation.current !== request) return;
      setItems([]);
      setMore(false);
      setFailed(true);
    }
  }

  function download() {
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([JSON.stringify(items, null, 2)], { type: "application/json" }));
    a.download = "confirmation-history.json";
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  }

  return (
    <details onToggle={e => {
      if (e.currentTarget.open) void load();
      else {
        generation.current++;
        setItems([]);
        setMore(false);
      }
    }}>
      <summary>{t($ => $.demand.confirmHistory)}</summary>
      {failed && <Button size="sm" onClick={() => void load()}>{t($ => $.demand.retry)}</Button>}
      {items.map(({ seq, at, detail: d }) => (
        <p key={seq} className="break-words">
          {new Date(at).toLocaleString()} · {d.stage} · {d.event} · {d.result} · {d.before} → {d.after}
          {" · "}{d.app_version} / {d.daemon_version} · {d.release.slice(0, 12)}
          {["no_device", "device_mismatch"].includes(d.result) && <> · {t($ => $.demand.confirmDevice)}</>}
          {d.after === "blocked" && <> · {t($ => $.demand.confirmError)}</>}
        </p>
      ))}
      {more && <Button size="sm" onClick={() => void load(items.at(-1)?.seq)}>{t($ => $.demand.confirmMore)}</Button>}
      {items.length > 0 && <Button size="sm" variant="outline" onClick={download}>{t($ => $.demand.confirmExport)}</Button>}
    </details>
  );
}
