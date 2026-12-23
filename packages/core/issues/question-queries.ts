import { reconcileQuestionPage } from "../api/issue-questions";
import { issueKeys } from "./queries";
import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { QuestionFilter, QuestionRetry } from "../api/issue-questions";
export type { QuestionCard } from "../api/issue-questions";

export function questionOptions(ws:string,issue:string,user?:string,filter:QuestionFilter={}) {
  return queryOptions({
    queryKey:["workspace",ws,"issue",issue,"questions",1,user,filter],
    queryFn:({signal})=>api.issueQuestions(ws,issue,filter,signal),
    enabled:!!ws && !!issue && !!user,
    structuralSharing: reconcileQuestionPage,
    staleTime:1500,gcTime:0,retry:false,refetchOnWindowFocus:"always",
    refetchInterval:query=>query.state.data?.items.some(q=>q.status==="open"||
      ["waiting","queued","running"].includes(q.execution?.status??"")) ? 4000 : filter.question_id || !query.state.data ? false : 30000,
  });
}

export function useRetryQuestion(ws:string,issue:string) {
  const refresh=useRefreshQuestions(ws,issue);
  return useMutation({
    mutationFn:({id,input}:{id:string;input:QuestionRetry})=>api.retryQuestion(ws,issue,id,input),
    onSettled: refresh,
  });
}

export function useCardDecision(ws:string,issue:string) {
  const refresh=useRefreshQuestions(ws,issue);
  return useMutation({
    mutationFn: async (change:{op:"decision"|"cancel"|"resume"|"start";input:import("../api/demand").DemandInput})=>{
      try {
        await api.issueDemand(ws,issue,change);
      } catch (error) {
        const input=change.input;
        if ("reply_id" in input && typeof input.reply_id==="string" && typeof input.question_id==="string") {
          const page=await api.issueQuestions(ws,issue,{question_id:input.question_id});
          if(page.items.some(item=>item.reply?.reply_id===input.reply_id))return;
        }
        throw error;
      }
    },
    retry:false,
    onSettled: refresh,
  });
}

function useRefreshQuestions(ws:string,issue:string) {
  const client=useQueryClient();
  return ()=>Promise.all([
    client.invalidateQueries({queryKey:["workspace",ws,"issue",issue]}),
    client.invalidateQueries({queryKey:["workspace",ws,"pending-questions"]}),
    client.invalidateQueries({queryKey:issueKeys.timeline(issue)}),
  ]);
}

export function useUIAction(ws:string,issue:string) {
  const refresh=useRefreshQuestions(ws,issue);
  return useMutation({
    mutationFn:({id,input}:{id:string;input:Record<string,unknown>})=>api.uiAction(ws,issue,id,input),
    retry:false,onSettled:refresh,
  });
}
