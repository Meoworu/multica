import { useId, useState } from "react";
import type { GeneralDecision } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

export function GeneralSelfTest({submit}: { submit: (input: GeneralDecision) => void }) {
  const { t } = useT("issues");
  const group = useId();
  const [kind,setKind] = useState<"defect"|"requirement">();
  const [note,setNote] = useState("");
  return (
    <fieldset className="space-y-2 rounded-md border p-3">
      <legend>{t($ => $.demand.selfTest)}</legend>
      <Button size="sm" disabled={!!kind || !!note.trim()} onClick={() => submit({ choice: "accept" })}>
        {t($ => $.demand.complete)}
      </Button>
      <div className="flex flex-wrap gap-3">
        {(["defect","requirement"] as const).map(value => (
          <label key={value} className="flex items-center gap-1">
            <input type="radio" name={group} value={value} checked={kind === value} onChange={() => setKind(value)} />
            {value === "defect" ? t($ => $.demand.defect) : t($ => $.demand.requirement)}
          </label>
        ))}
      </div>
      <Input aria-label={t($ => $.demand.reason)} placeholder={t($ => $.demand.reason)}
        maxLength={8192} value={note} onChange={e => setNote(e.target.value)} />
      <div className="flex gap-2">
        <Button size="sm" variant="outline" disabled={!kind || !note.trim()}
          onClick={() => kind && submit({ choice:"revise", revision_kind:kind, note:note.trim() })}>
          {t($ => $.demand.revise)}
        </Button>
        {(kind || note) && <Button size="sm" variant="ghost" onClick={() => {setKind(undefined);setNote("");}}>
          {t($ => $.demand.cancel)}
        </Button>}
      </div>
    </fieldset>
  );
}
