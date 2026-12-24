"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { projectResourcesOptions } from "@multica/core/projects";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";

export function useCheckoutFields(wsId: string, projectId?: string | null) {
  const { t } = useT("issues");
  const [selection, setSelection] = useState({ projectId, id: "", branch: "" });
  const local = !!projectId && typeof window !== "undefined" && (
    ("desktopAPI" in window && typeof window.desktopAPI === "object" && window.desktopAPI !== null && "resourceSubscription" in window.desktopAPI) ||
    (typeof process !== "undefined" && process.env.NEXT_PUBLIC_LOCAL_WORKBENCH === "1" && window.location.hostname === "127.0.0.1")
  );
  const { data } = useQuery({
    ...projectResourcesOptions(wsId, projectId ?? ""),
    enabled: !!local,
  });
  const dirs = local ? data?.filter(r => r.resource_type === "local_directory") ?? [] : [];
  const selected = selection.projectId === projectId && dirs.find(r => r.id === selection.id);
  const directory = selected || (dirs.length === 1 ? dirs[0] : undefined);
  const branch = selected ? selection.branch : "";
  const label = t($ => $.checkout_branch);
  return {
    input: directory && branch.trim() ? { checkout: { resource_id: directory.id, branch: branch.trim() } } : {},
    reset: () => setSelection({ projectId, id: "", branch: "" }),
    fields: dirs.length > 0 && (
      <div className="flex gap-2 px-5 py-2">
        <select aria-label={t($ => $.checkout_directory)} value={directory?.id ?? ""}
          onChange={e => setSelection({ projectId, id: e.target.value, branch: "" })}>
          <option value="" disabled>—</option>
          {dirs.map(r => <option key={r.id} value={r.id}>{"local_path" in r.resource_ref && typeof r.resource_ref.local_path === "string" ? r.resource_ref.local_path : r.label}</option>)}
        </select>
        <Input aria-label={label} placeholder={label} disabled={!directory} value={branch}
          onChange={e => directory && setSelection({ projectId, id: directory.id, branch: e.target.value })} />
      </div>
    ),
  };
}
