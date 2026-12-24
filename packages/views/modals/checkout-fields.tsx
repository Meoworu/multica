"use client";

import { useIssueDraftStore, type IssueCreateShared } from "@multica/core/issues/stores/draft-store";
import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { projectResourcesOptions } from "@multica/core/projects";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";

export function useCheckoutFields(wsId: string, projectId?: string | null, onDefaultTitle?: (previous: string, next: string) => void) {
  const { t } = useT("issues");
  const pmoRef = useRef<HTMLInputElement>(null);
  const [selection, setSelection] = useState({ projectId, id: "" });
  const setShared = useIssueDraftStore(s => s.setShared);
  const [fields, setFields] = useState(() => {
    const { pmo, branch, technicalDocument } = useIssueDraftStore.getState().draft.shared;
    return { pmo, branch, technicalDocument };
  });
  const { pmo = "", branch, technicalDocument = "" } = fields;
  const update = (patch: Partial<IssueCreateShared>) => {
    setFields(previous => ({ ...previous, ...patch }));
    setShared(patch);
  };
  const local = typeof window !== "undefined" && (
    ("desktopAPI" in window && typeof window.desktopAPI === "object" && window.desktopAPI !== null && "resourceSubscription" in window.desktopAPI) ||
    (typeof process !== "undefined" && process.env.NEXT_PUBLIC_LOCAL_WORKBENCH === "1" && window.location.hostname === "127.0.0.1")
  );
  const { data } = useQuery({
    ...projectResourcesOptions(wsId, projectId ?? ""),
    enabled: local && !!projectId,
  });
  const dirs = local && projectId ? data?.filter(r => r.resource_type === "local_directory") ?? [] : [];
  const selected = selection.projectId === projectId && dirs.find(r => r.id === selection.id);
  const directory = selected || (dirs.length === 1 ? dirs[0] : undefined);
  const target = branch?.trim() || pmo.trim();
  const label = t($ => $.checkout_branch);
  const details = [
    `PMO: ${pmo.trim()}`,
    `分支: ${target}`,
    technicalDocument.trim() && `技术文档: ${technicalDocument.trim()}`,
  ].filter(Boolean).join("  \n");
  return {
    pmoRef,
    ready: !local || !!pmo.trim(),
    description: (body?: string) => local ? [details, body].filter(Boolean).join("\n\n") : body,
    prompt: (body: string) => local
      ? `默认标题为 ${pmo.trim()}，请将以下字段原样保留在任务描述中。\n${details}\n\n${body}`
      : body,
    input: directory ? { checkout: { resource_id: directory.id, branch: target } } : {},
    reset: () => {
      setSelection({ projectId, id: "" });
      if (local) update({ pmo: undefined, branch: undefined, technicalDocument: undefined });
    },
    fields: local && (
      <div className="flex flex-col gap-2 px-5 py-2">
        {dirs.length > 0 && (
          <select className="w-full truncate" aria-label={t($ => $.checkout_directory)} value={directory?.id ?? ""}
            onChange={e => setSelection({ projectId, id: e.target.value })}>
            <option value="" disabled>—</option>
            {dirs.map(r => <option key={r.id} value={r.id}>{"local_path" in r.resource_ref && typeof r.resource_ref.local_path === "string" ? r.resource_ref.local_path : r.label}</option>)}
          </select>
        )}
        <div className="grid grid-cols-2 gap-2">
          <Input ref={pmoRef} aria-label={t($ => $.checkout_pmo)} required placeholder={`${t($ => $.checkout_pmo)} *`} value={pmo}
            onChange={e => {
              update({ pmo: e.target.value });
              const next = e.target.value.trim();
              if (onDefaultTitle) onDefaultTitle(pmo.trim(), next);
              else {
                const { draft, setManual } = useIssueDraftStore.getState();
                if (!draft.manual.title || draft.manual.title === pmo.trim()) setManual({ title: next });
              }
            }} />
          <Input aria-label={label} placeholder={label} value={branch ?? pmo.trim()}
            onChange={e => update({ branch: e.target.value })}
            onBlur={() => { if (!branch?.trim()) update({ branch: undefined }); }} />
        </div>
        <Input aria-label={t($ => $.technical_document)} placeholder={t($ => $.technical_document)}
          value={technicalDocument} onChange={e => update({ technicalDocument: e.target.value })} />
      </div>
    ),
  };
}
