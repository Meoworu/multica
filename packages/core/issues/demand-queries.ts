import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { DemandInput, DemandOperation } from "../api/demand";

export { canChangeDemand, canPublishDemand, type Demand, type DemandInput } from "../api/demand";

export function demandOptions(workspaceId: string, issueId: string) {
  return queryOptions({
    queryKey: ["workspace", workspaceId, "issue", issueId, "demand"],
    queryFn: () => api.issueDemand(workspaceId, issueId),
    enabled: !!workspaceId && !!issueId,
    retry: false,
    refetchInterval: query => {
      const item = query.state.data;
      return item && item.active_task_id ? 5000 : false;
    },
  });
}

export function demandArchiveOptions(workspaceId: string, issueId: string, run: string, digest: string) {
  return queryOptions({
    queryKey: [...demandOptions(workspaceId, issueId).queryKey, "archive", run, digest],
    queryFn: () => api.demandArchive(workspaceId, issueId, run, digest),
    enabled: Boolean(workspaceId && issueId && run && digest),
  });
}

export function useChangeDemand(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (change: { op: DemandOperation; input: DemandInput }) => api.issueDemand(workspaceId, issueId, change),
    onSettled: () => client.invalidateQueries({ queryKey: demandOptions(workspaceId, issueId).queryKey }),
  });
}
