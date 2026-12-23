"use client";

import { useState } from "react";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";

export function developmentInput(pmo: string, branch: string) {
  if (!pmo.trim()) return undefined;
  return { pmo: pmo.trim(), ...(branch && { branch }) };
}

export function useDevelopmentFields(enabled: boolean) {
  const { t } = useT("issues");
  const [pmo, setPmo] = useState("");
  const [branch, setBranch] = useState("");
  const local = enabled && typeof window !== "undefined" && (
    ("desktopAPI" in window && typeof window.desktopAPI === "object" && window.desktopAPI !== null &&
      "resourceSubscription" in window.desktopAPI) ||
    (typeof process !== "undefined" && process.env.NEXT_PUBLIC_LOCAL_WORKBENCH === "1" && window.location.hostname === "127.0.0.1")
  );
  return {
    input: local ? developmentInput(pmo, branch) : undefined,
    reset() { setPmo(""); setBranch(""); },
    fields: local && (
      <div className="flex gap-2 px-5 py-2">
        <Input aria-label={t($ => $.demand.pmo)} placeholder={t($ => $.demand.pmo)} value={pmo} onChange={event => setPmo(event.target.value)} />
        <Input aria-label={t($ => $.demand.branch)} placeholder={pmo.trim() || t($ => $.demand.branch)}
          disabled={!pmo.trim()} value={branch} onChange={event => setBranch(event.target.value)} />
      </div>
    ),
  };
}
