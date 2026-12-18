import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { issueKeys } from "./queries";
import { api } from "../api";
import type { DemandInput, DemandOperation } from "../api/demand";

export { type Demand, type DemandInput } from "../api/demand";

export function demandOptions(workspaceId: string, issueId: string) {
  return queryOptions({
    queryKey: ["workspace", workspaceId, "issue", issueId, "demand"],
    queryFn: () => api.issueDemand(workspaceId, issueId),
    enabled: !!workspaceId && !!issueId,
    retry: false,
    refetchInterval: query => {
      const item = query.state.data;
      return item?.status === "released" ? false : 5000;
    },
  });
}

export function useChangeDemand(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (change: { op: DemandOperation; input: DemandInput }) => api.issueDemand(workspaceId, issueId, change),
    onSettled: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ["workspace", workspaceId, "issue", issueId] }),
        client.invalidateQueries({ queryKey: issueKeys.all(workspaceId) }),
      ]);
    },
  });
}
