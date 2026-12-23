"use client";

import { useRef, useState } from "react";
import { useUIAction, type Demand, type QuestionCard } from "@multica/core/issues";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useT } from "../../i18n";

type UISessionCardProps = {
  item: Pick<Demand, "workspace_id" | "issue_id" | "revision"> & {
    state: Pick<Demand["state"], "ui_session" | "candidate_tree">;
  };
  card: Pick<QuestionCard, "id" | "allowed_actions">;
};

export function UISessionCard({ item, card }: UISessionCardProps) {
  const {t}=useT("issues");
  const [selected,setSelected]=useState<string[]>([]);
  const last=useRef<{key:string;id:string}|null>(null);
  const save=useUIAction(item.workspace_id,item.issue_id);
  const session=item.state.ui_session;
  const prompt=session?.prompt;
  if(!session || !prompt || session.candidate!==item.state.candidate_tree) return <p>{t($=>$.comment.question.inactive)}</p>;
  const labels:Record<string,string>={
    login:t($=>$.demand.uiLogin),select:t($=>$.demand.uiSelect),manual:t($=>$.demand.manual),
    ack:t($=>$.demand.uiRead),accept:t($=>$.demand.uiAccept),retry:t($=>$.demand.retest),repair:t($=>$.demand.repair),
  };
  function submit(action:string) {
    if(!session || !prompt || save.isPending) return;
    const payload={session_id:session.session_id,round:session.round,revision:item.revision,step:prompt.step,
      action,case_ids:action==="select"?selected:undefined,report_digest:prompt.report_digest};
    const key=JSON.stringify(payload);
    if(last.current?.key!==key) last.current={key,id:crypto.randomUUID()};
    save.mutate({id:card.id,input:{...payload,reply_id:last.current.id}});
  }
  return <fieldset disabled={save.isPending} className="space-y-2 break-words">
    <legend>{t($=>$.demand.ui)} · {prompt.device}</legend>
    <p className="whitespace-pre-wrap">{prompt.lines.join("\n")}</p>
    {prompt.step==="selection" && Object.entries(prompt.cases??{}).map(([id,label])=>
      <label key={id} className="flex items-center gap-2">
        <Checkbox checked={selected.includes(id)} onCheckedChange={checked=>setSelected(prev=>checked?[...prev,id]:prev.filter(v=>v!==id))}/>
        {id} · {label}
      </label>)}
    <div className="flex flex-wrap gap-2">{prompt.actions.filter(a=>card.allowed_actions.includes(a)&&labels[a]).map(action=>
      <Button key={action} size="sm" disabled={action==="select"&&!selected.length} onClick={()=>submit(action)}>{labels[action]}</Button>)}</div>
    {save.error && <p role="alert">{save.error.message}</p>}
  </fieldset>;
}
