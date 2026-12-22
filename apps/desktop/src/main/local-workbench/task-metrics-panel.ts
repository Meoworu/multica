// Runs in the sandboxed, network-disabled settings document. Values from
// the local API are assigned only through textContent.
export const queuePanel = `
const zh=document.documentElement.lang==="zh-CN";
const t=(cn,en)=>zh?cn:en;
const get=id=>document.getElementById(id);
const text=(id,value)=>{get(id).textContent=value};
const node=(tag,value)=>{
  const el=document.createElement(tag);el.textContent=value??"—";return el;
};
const button=(label,action)=>{
  const b=node("button",label);b.type="button";b.onclick=action;return b;
};
const date=v=>v?new Date(v).toLocaleString(zh?"zh-CN":"en"):"—";
const size=v=>v>=1000000?(v/1000000).toFixed(2)+" MB":Math.ceil(v/1000)+" KB";
const reasons={
  target_changed:t("请切回原目标重试","Restore the original destination"),
  lookup_failed:t("查重失败，暂缓写入","Duplicate check failed, write deferred"),
  missing_pmo:t("历史记录，可重试","Legacy record, retry available"),
  invalid_trace:t("任务标识无效","Invalid task identity"),
  auth:t("认证或权限错误","Check credentials and access"),
  unknown_write:t("未收到成功回执","Unconfirmed write"),
  rate_limited:t("请求过于频繁","Rate limited"),
  fact_conflict:t("汇总数据冲突","Conflicting data"),
  optional_column:t("部分字段无法写入","Optional fields rejected"),
  write_failed:t("写入失败","Write failed"),
  query_failed:t("查询失败","Query failed")
};
const failure=code=>Object.hasOwn(reasons,code)?reasons[code]:code||"—";
let page=1,dirty=false,waiting=false,available=0,running=false,expanded="",confirmation=null,offset=0;
let unavailable="";
function controls(){
  get("batch").disabled=dirty||waiting||running||!available;
  get("cleanup").disabled=waiting||running;
  text("batch",running?t("上报中…","Sending…"):t("一键上报","Send all")+" ("+available+")");
  text("draft",dirty?t("请先保存配置再上报","Save changes before sending"):running?t("正在上报","Sending"):waiting?t("正在刷新","Refreshing"):available?"":unavailable);
}
function ask(op,value=""){
  if(waiting)return;
  waiting=true;controls();text("notice","");
  document.title="queue:"+op+":"+value+":"+Date.now();
}
function render(q){
  if(!q.total)page=1;
  if((page-1)*20>=q.total && page>1){page=Math.ceil(q.total/20);ask("list",page);return}
  available=q.sendable;running=!!q.progress?.running;
  unavailable=!fields.url.value.trim()?t("请填写地址","Enter endpoint"):
    !fields.link.value.trim()?t("请填写表格链接","Enter table link"):
    !hasKey?t("请填写密钥","Enter API key"):
    !rangeChoice.disabled?t("请保存上报范围","Save reporting range"):
    q.reason==="target_changed"?reasons.target_changed:
    q.sending?t("正在发送，请稍后刷新","Sending, refresh later"):
    q.historyCount&&!q.total?t("任务在范围外，请包含历史未报任务","Include earlier tasks to send"):
    q.total?t("请检查配置或切回原目标","Check configuration or restore destination"):t("暂无可上报任务","No tasks available");
  const p=q.progress;
  if(p)text("progress",t("已处理 ","Processed ")+(p.sent+p.retry+p.skipped)+"/"+p.total+
    t(" · 成功 "," · Sent ")+p.sent+t(" · 失败 "," · Failed ")+p.retry+t(" · 跳过 "," · Skipped ")+p.skipped);
  text("pending",q.pending);text("failed",q.failed);text("sending",q.sending);
  get("failed").classList.toggle("failure",q.failed>0);
  text("last",date(q.last));text("reason",q.reason?failure(q.reason):"");get("reason").hidden=!q.reason;
  text("historyCount",q.historyCount?t("另有历史未报任务 ","Earlier unsent tasks ")+q.historyCount:"");
  const body=get("items");
  body.replaceChildren();
  const states={pending:t("待报","Pending"),failed:t("失败","Failed"),sending:t("上报中","Sending")};
  for(const item of q.rows){
    const tr=document.createElement("tr");
    const name=node("td",item.title);name.prepend(node("small",item.identifier));
    tr.append(name,node("td",item.project),node("td",date(item.triggered)),node("td",item.result||"—"),
      node("td",states[item.status]||"—"),node("td",date(item.attempted)),node("td",failure(item.reason)));
    const action=document.createElement("td");
    action.append(button(t("详情","Details"),()=>{expanded=item.issue;ask("preview",item.issue)}));
    tr.append(action);body.append(tr);
  }
  get("empty").hidden=q.total!==0;get("grid").hidden=q.total===0;
  text("page",page+" / "+Math.max(1,Math.ceil(q.total/20))+t(" · 共 "," · Total ")+q.total);
  get("prev").disabled=page===1;get("next").disabled=page*20>=q.total;
  const m=q.maintenance;
  if(m){
    get("cleanup").hidden=false;
    text("storage",t("可见范围内的上报数据约 ","Visible report data ~ ")+size(m.bytes)+t(" · 最早积压 "," · Oldest ")+date(m.oldest)+
      t(" · 最近维护 "," · Maintenance ")+date(m.last)+" "+({ok:t("完成","Done"),failed:t("失败","Failed"),running:t("进行中","Running")}[m.result]||""));
    text("warning",m.warning?t("容量或积压时间已达预警线，请检查配置并处理积压。","Storage or backlog warning. Check settings and pending tasks."):"");
  }
  controls();
}
function showCandidates(){
  const c=confirmation;
  text("estimate",c.rows.length+t(" 条，预计释放 "," tasks, estimated savings ")+size(c.bytes));
  get("candidates").replaceChildren(...c.rows.slice(offset,offset+20).map(r=>node("li",r.title+" · "+r.issue)));
  get("back").disabled=offset===0;get("more").disabled=offset+20>=c.rows.length;
  get("confirm").disabled=!c.rows.length;
  if(!get("confirmBox").open)get("confirmBox").showModal();
}
window.queueResult=(op,data,error)=>{
  if(op==="page")op="list";
  if(op!=="poll")waiting=false;
  if(error){
    if(op==="list"||op==="poll"){available=0;unavailable=t("请检查访问权限并刷新","Check access and refresh");get("cleanup").hidden=true;text("storage","");text("warning","");get("detail").close();get("confirmBox").close();confirmation=null;get("items").replaceChildren();get("grid").hidden=true;}
    if(op==="batch")running=false;
    text("notice",op==="preview"?t("预览失败，请检查汇总数据冲突或访问权限","Preview unavailable. Check for conflicting data or access changes."):op==="list"?t("无法读取列表，请检查权限或升级本地服务","Queue unavailable. Check access or update local services."):t("操作未完成，请刷新重试","Operation failed. Refresh and retry."));
  }else if(op==="list"||op==="poll"){render(data)}
  else if(op==="preview"){
    const details=get("fields");details.replaceChildren();
    for(const col of columns){details.append(node("dt",col),node("dd",data[col]))}
    get("detail").showModal();
  }else if(op==="cleanup-preview"){
    confirmation=data;offset=0;showCandidates();
  }else{
    if(op==="cleanup-confirm")text("cleanResult",t("已清理 ","Removed ")+data.removed+t(" · 跳过 "," · Skipped ")+data.skipped);
    ask("list",page);
  }
  controls();
};
form.addEventListener("input",()=>{dirty=true;controls()});
window.saved=()=>{dirty=false;page=1;controls();if(!waiting)ask("list",page)};
get("prev").onclick=()=>{if(!waiting)ask("page",--page)};
get("next").onclick=()=>{if(!waiting)ask("page",++page)};
get("refresh").onclick=()=>ask("list",page);
get("batch").onclick=()=>{if(!dirty&&!running){running=true;ask("batch")}};
get("cleanup").onclick=()=>ask("cleanup-preview");
get("back").onclick=()=>{offset-=20;showCandidates()};
get("more").onclick=()=>{offset+=20;showCandidates()};
get("confirm").onclick=()=>{get("confirmBox").close();ask("cleanup-confirm",confirmation.token)};
get("cancel").onclick=()=>get("confirmBox").close();
get("closeDetail").onclick=()=>get("detail").close();
window.queuePage=(onlyRunning=false)=>onlyRunning&&!running?0:page;
`;
