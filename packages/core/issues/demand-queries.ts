import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { issueKeys } from "./queries";
import { api } from "../api";
import { demandSchema } from "../api/demand";
import type { DemandInput, DemandOperation } from "../api/demand";

export { type Demand, type DemandInput, type GeneralDecision } from "../api/demand";
export type { MaterialChange, MaterialSource, MaterialState } from "../api/demand-materials";

export function demandEntryOptions(workspaceId: string, issueId: string, squadId: string) {
  return queryOptions({
    queryKey: ["workspace", workspaceId, "issue", issueId, "demand-entry", squadId],
    queryFn: () => api.issueDemandEntry(workspaceId, issueId, squadId),
    retry: false,
  });
}

export function demandOptions(workspaceId: string, issueId: string,userId?:string) {
  return queryOptions({
    queryKey: ["workspace", workspaceId, "issue", issueId, "demand",userId],gcTime:0,
    queryFn: () => api.issueDemand(workspaceId, issueId),
    structuralSharing: (previous, incoming) => {
      const old = demandSchema.safeParse(previous);
      const next = demandSchema.safeParse(incoming);
      if (!old.success || !next.success || old.data.id !== next.data.id) return incoming;
      // Preparation and the attached run have separate revision sequences.
      if (old.data.phase === "preparation" && next.data.phase !== "preparation") return incoming;
      if (old.data.phase !== "preparation" && next.data.phase === "preparation") return previous;
      return old.data.revision > next.data.revision ? previous : incoming;
    },
    enabled: !!workspaceId && !!issueId && !!userId,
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
        client.invalidateQueries({queryKey:["workspace",workspaceId,"pending-questions"]}),
        client.invalidateQueries({ queryKey: ["workspace", workspaceId, "issue", issueId] }),
        client.invalidateQueries({ queryKey: issueKeys.all(workspaceId) }),
      ]);
    },
  });
}

export const confirmationHistory=(ws:string,issue:string,before?:number)=>api.confirmationHistory(ws,issue,before)
export const reportConfirmationAccess=(ws:string,issue:string,reason:string,id:string)=>api.confirmationAccess(ws,issue,reason,id)

export function pendingQuestionsOptions(ws:string,user?:string) {
  return queryOptions({
    queryKey:["workspace",ws,"pending-questions",user],
    queryFn:()=>api.pendingQuestions(ws),
    enabled:!!ws && !!user,
    refetchInterval:15000,
    staleTime:5000,
    retry:false
  });
}

export const uploadManualImage=(issueId:string,file:File)=>api.uploadFile(file,{issueId})
