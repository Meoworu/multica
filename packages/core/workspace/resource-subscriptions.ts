import { createContext } from "react";
import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { api, parseWithFallback } from "../api";
import { parseResourceOperation, type ResourceOperation } from "../api/resource-subscriptions";
import { issueWorkflowKeys } from "../issue-workflows/queries";
import { issueStatusKeys } from "../issue-statuses/queries";
import { workspaceKeys } from "./queries";

export { canConfirmResourceOperation } from "../api/resource-subscriptions";
export type { ResourceOperation, ResourceSubscription } from "../api/resource-subscriptions";

type SubscriptionRef = { subscription_id: string; revision: number };

type ResourceCommand =
  | { action: "install"; repository: string; branch: string; directory: string; trust: true; auto_update: boolean }
  | { action: "resume"; subscription_id?: string; operation_id: string; candidate_id: string; git_commit: string; manifest_sha256: string; runtime_id: string }
  | { action: "cancel"; operation_id: string; subscription_id?: string }
  | (SubscriptionRef & { action: "check"; branch?: string })
  | (SubscriptionRef & { action: "remove" })
  | (SubscriptionRef & { action: "toggle"; auto_update: boolean })
  | (SubscriptionRef & {
      action: "decision"; decision: "apply" | "keep"; candidate_id: string;
      operation_id: string; git_commit: string; manifest_sha256: string;
    });

export interface LocalResourceHost {
  invoke(input: { workspace_id: string } & (ResourceCommand | { action: "status" })): Promise<unknown>;
}

export const LocalResourceContext = createContext<LocalResourceHost | null>(null);

export function resourceAccessOptions(host: LocalResourceHost, wsId: string) {
  return queryOptions({
    queryKey: ["workspaces", wsId, "resource-access"],
    queryFn: async () => {
      const status = await host.invoke({ action: "status", workspace_id: wsId });
      return parseWithFallback(status, z.object({ resource_downloads: z.boolean() }),
        { resource_downloads: false }, { endpoint: "local.resource.status" }).resource_downloads;
    },
    refetchOnWindowFocus: "always",
  });
}

export function resourceSubscriptionsOptions(wsId: string) {
  return queryOptions({
    queryKey: ["workspaces", wsId, "resource-subscriptions"],
    queryFn: () => api.listResourceSubscriptions(wsId),
  });
}

export function resourceSubscriptionOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: ["workspaces", wsId, "resource-subscriptions", id],
    queryFn: () => api.getResourceSubscription(wsId, id),
  });
}

export function useResourceMutation(
  host: LocalResourceHost,
  wsId: string,
  onResult: (result: ResourceOperation, input: ResourceCommand) => void,
  onFailure: () => void,
) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (input: ResourceCommand) =>
      parseResourceOperation(await host.invoke({ ...input, workspace_id: wsId })),
    onError: onFailure,
    onSuccess: onResult,
    onSettled: (result) => {
      void client.invalidateQueries({ queryKey: resourceSubscriptionsOptions(wsId).queryKey });
      if (result?.state === "applied") {
        for (const key of [workspaceKeys.agents, workspaceKeys.skills, workspaceKeys.squads, issueWorkflowKeys.all, issueStatusKeys.all]) {
          void client.invalidateQueries({ queryKey: key(wsId) });
        }
      }
    },
  });
}
