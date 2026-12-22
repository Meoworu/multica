import { BrowserWindow } from "electron";
import { queuePanel } from "./task-metrics-panel";
import type { QueueAccess } from "./task-metrics-queue";
import { metricsStyles, queueStyles } from "./task-metrics-styles";
import { z } from "zod";
import { columns, type Preset } from "./task-metrics-gateway";

const formSchema = z.object({
  url: z.string().trim(),
  link: z.string().trim(),
  key: z.string().trim().default(""),
  issue: z.string().trim().default(""),
  enabled: z.literal("on").optional().transform(Boolean),
  range: z.enum(["now","history"]).optional(),
  history: z.literal("on").optional().transform(Boolean),
  clear: z.literal("on").optional().transform(Boolean),
});
const stats = z.object({
  pending: z.number(),
  failed: z.number(),
  uncertain: z.number(),
  last: z.number().nullable(),
  reason: z.string().nullable(),
});

export async function settingsWindow(
  zh: boolean,
  settings: { enabled: boolean; history: boolean; since?:number },
  config: Preset,
  status: unknown,
  run: (action: string, form: z.infer<typeof formSchema>) => Promise<void>,
  hasPreset: boolean,
  queue: QueueAccess,
) {
  const t = (cn: string, en: string) => (zh ? cn : en);
  const s = stats.parse(status);
  const win = new BrowserWindow({
    title: t("数据上报", "Task reporting"),
    width: 680,
    minWidth: 400,
    height: 800,
    show: false,
    webPreferences: {
      sandbox: true,
      contextIsolation: true,
      nodeIntegration: false,
      partition: "metrics-settings",
      devTools: false,
    },
  });
  const wc = win.webContents;
  wc.setWindowOpenHandler(() => ({ action: "deny" }));
  wc.on("will-navigate", (e) => e.preventDefault());
  const last = s.last
    ? new Date(s.last).toLocaleString(zh ? "zh-CN" : "en")
    : "—";
  const html = `<!doctype html><html lang="${zh ? "zh-CN" : "en"}">
 <meta charset=utf-8><meta http-equiv="Content-Security-Policy" content="default-src 'none';style-src 'unsafe-inline';form-action 'none'">
 <style>${metricsStyles}${queueStyles}</style>
 <header><h1>${t("数据上报", "Task reporting")}</h1><span id=mode></span></header>
 <div class=stats>
   <span>${t("待报", "Pending")}<strong id=pending>${s.pending}</strong></span>
   <span>${t("失败", "Failed")}<strong id=failed class="${s.failed ? "failure" : ""}">${s.failed}</strong></span>
   <span>${t("上报中", "Sending")}<strong id=sending>0</strong></span>
   <span class=last>${t("最近成功", "Last sent")} &nbsp;<span id=last>${last}</span></span>
 </div>
 <p id=reason hidden></p>
 <form autocomplete=off>
   <section>
     <div class=row>
       <h2><label for=enabled>${t("自动上报", "Automatic reporting")}</label></h2>
       <input type=checkbox role=switch id=enabled name=enabled>
     </div>
     <p class=hint>${t("每 10 分钟自动上报首次进入待自测、完成或取消的任务，成功后不再更新", "Report every 10 minutes when tasks reach pending self-test, completion or cancellation. Successful tasks are skipped.")}</p>
     <fieldset id=rangeChoice ${settings.since || settings.history ? "hidden" : ""}>
       <legend>${t("请选择上报范围并保存", "Choose and save a reporting range")}</legend>
       <label><input type=radio name=range value=now checked>${t("从现在开始","From now on")}</label>
       <label><input type=radio name=range value=history>${t("包含历史未报任务","Include earlier unsent tasks")}</label>
     </fieldset>
     <label id=historyLabel class="check history"><input type=checkbox name=history>${t("包含启用前未上报的本地任务", "Include earlier unsent tasks")}</label>
     <details><summary>${t("任务汇总 · 23 个字段", "Task summary · 23 columns")}</summary>
       <ul>${columns.map((name) => `<li>${name}</li>`).join("")}</ul>
     </details>
   </section>
   <section>
     <h2>${t("连接配置", "Connection settings")}</h2>
     <label class=field>Qdify API<input name=url spellcheck=false placeholder="https://…/v1/workflows/run"></label>
     <div class=field>
       <div class=row>
         <label for=key>API Key</label>
         <label class=check><input type=checkbox name=clear>${t("清空密钥", "Clear key")}</label>
       </div>
       <input id=key name=key type=password autocomplete=new-password>
     </div>
     <label class=field>${t("飞书多维表格链接", "Feishu Base URL")}
       <input name=link spellcheck=false placeholder="${t("粘贴多维表格链接", "Paste a Feishu Base URL")}">
       <small id=target hidden></small>
     </label>
   </section>
   <div class=actions>
     <button type=button id=restore ${hasPreset ? "" : "disabled"} title="${hasPreset ? "" : t("没有默认配置", "No preset available")}">${t("恢复默认", "Restore defaults")}</button>
     <button type=button id=test>${t("测试连接", "Test connection")}</button>
     <button type=button id=save>${t("保存", "Save")}</button>
   </div>
 </form><output role=status></output>
 <section id=queue>
   <div class=row><h2>${t("待上报数据", "Reporting queue")}</h2>
   <div class=inline><button id=refresh>${t("刷新", "Refresh")}</button><button id=batch disabled>${t("一键上报", "Send all")}</button></div></div>
   <p class=hint id=historyCount></p><p class=hint id=draft></p>
   <p role=status id=progress></p><p role=alert id=notice></p>
   <p id=empty hidden>${t("暂无待上报数据", "No pending reports")}</p>
   <div id=grid hidden><table><thead><tr>${(zh ? ["任务", "项目", "触发时间", "执行结果", "状态", "最近尝试", "失败原因", "详情"] : ["Task", "Project", "Triggered", "Result", "Status", "Last attempt", "Reason", "Details"]).map((h) => `<th>${h}</th>`).join("")}</tr></thead><tbody id=items></tbody></table></div>
   <div class=row><small id=page></small><div class=inline><button id=prev disabled>${t("上一页", "Previous")}</button><button id=next disabled>${t("下一页", "Next")}</button></div></div>
   <p id=storage class=hint></p><p id=warning></p>
   <button id=cleanup hidden>${t("清理长期失败记录", "Clean up long-term failures")}</button>
   <p id=cleanResult role=status></p>
 </section>
 <dialog id=detail><h2>${t("上报内容预览", "Report preview")}</h2><p class=hint>${t("未冻结的内容为预估值，以实际发送时为准。", "Unfrozen values may change before sending.")}</p><dl id=fields></dl><button id=closeDetail>${t("关闭", "Close")}</button></dialog>
 <dialog id=confirmBox><h2>${t("清理持续失败超过 30 天的记录", "Clear reports failing for over 30 days")}</h2>
 <p id=estimate></p><ul id=candidates></ul>
 <div class=actions><button id=back>${t("上一页", "Previous")}</button><button id=more>${t("下一页", "Next")}</button></div>
 <p>${t("清理后将停止补报，明细无法恢复。原任务和飞书数据不受影响。", "This permanently removes report details and stops retries. Tasks and Feishu records are unaffected.")}</p>
 <div class=actions><button id=cancel>${t("取消", "Cancel")}</button><button id=confirm>${t("确认清理", "Confirm cleanup")}</button></div></dialog></html>`;
  await win.loadURL("data:text/html;charset=utf-8," + encodeURIComponent(html));
  const reason =
    s.reason === "query_failed"
      ? t(
          "上次上报查询失败，请检查连接配置和表格权限",
          "Last query failed. Check the connection and table permissions.",
        )
      : s.reason;
  const enabled = t("已开启", "Enabled");
  const local = t("仅本地记录", "Local only");
  await wc.executeJavaScript(`(()=>{
    const form=document.forms[0], fields=form.elements;
    const mode=document.getElementById("mode"), output=document.querySelector("output");
    const reason=document.getElementById("reason"), target=document.getElementById("target");
    reason.textContent=${JSON.stringify(reason)};
    reason.hidden=!reason.textContent;
    fields.url.value=${JSON.stringify(config.url)};
    fields.link.value=${JSON.stringify(config.link)};
    fields.enabled.checked=${settings.enabled};
    const rangeChoice=document.getElementById("rangeChoice");
    rangeChoice.disabled=rangeChoice.hidden;
    document.getElementById("historyLabel").hidden=!rangeChoice.hidden;
    fields.history.checked=${settings.history};
    let hasKey=${Boolean(config.key)};
    function updateMode(){
      const on=fields.enabled.checked && fields.url.value.trim() && fields.link.value.trim() && hasKey;
      mode.classList.toggle("active",Boolean(on));
      mode.textContent=on ? "${enabled}" : "${local}";
      fields.key.placeholder=hasKey ? "••••••••" : "";
    }
    function updateTarget(){
      try {
        const u=new URL(fields.link.value);
        target.textContent=u.hostname+" / "+(u.searchParams.get("table")||"—");
      } catch { target.textContent="" }
      target.hidden=!target.textContent;
    }
    updateMode();
    updateTarget();
    fields.link.oninput=updateTarget;
    function origin(){try{return new URL(fields.url.value).origin}catch{return ""}}
    let savedOrigin=origin(), previousOrigin=savedOrigin;
    fields.url.oninput=()=>{
      const next=origin();
      if(previousOrigin!==next)fields.key.value="";
      fields.key.placeholder=hasKey && next===savedOrigin ? "••••••••" : "";
      previousOrigin=next;
    };
    fields.clear.onchange=()=>{fields.key.disabled=fields.clear.checked};
    form.onsubmit=e=>e.preventDefault();
    form.oninput=()=>{output.textContent=""};
    const messages=${JSON.stringify({
      test: t("正在测试连接…", "Testing connection…"),
      save: t("正在保存…", "Saving…"),
      restore: t("正在恢复默认配置…", "Restoring defaults…"),
    })};
    for(const button of form.querySelectorAll("button"))button.onclick=()=>{
      if(form.inert)return;
      output.dataset.state="busy";
      output.textContent=messages[button.id];
      form.inert=true;
      form.setAttribute("aria-busy","true");
      document.title=button.id+"-"+Date.now();
    };
    window.finishAction=(action,ok,message)=>{
      if(ok && action==="save"){
        hasKey=!fields.clear.checked && (Boolean(fields.key.value.trim()) || (hasKey && origin()===savedOrigin));
        savedOrigin=origin();
        if(fields.clear.checked)fields.enabled.checked=false;
        fields.key.value="";
        fields.key.disabled=false;
        fields.clear.checked=false;
        if(!rangeChoice.disabled){
          fields.history.checked=fields.range.value==="history";
          rangeChoice.disabled=rangeChoice.hidden=true;
          document.getElementById("historyLabel").hidden=false;
        }
        updateMode();window.saved();
      }
      form.inert=false;
      form.removeAttribute("aria-busy");
      output.dataset.state=ok ? "success" : "error";
      output.textContent=message;
      document.getElementById(action).focus({preventScroll:true});
    };
    const columns=${JSON.stringify(columns)};
    ${queuePanel}
  })()`);
  let busy = false;
  let polling = false;
  // Keep the last sample in this window only. Explicit refreshes and batch
  // completion always reload usage, even before the next periodic sample.
  let nextUsageAt = 0;
  async function handleQueue(op: string, value: string) {
    if (win.isDestroyed()) return;
    let data: unknown = null;
    try {
      const sample =
        op === "list" || (op === "poll" && Date.now() >= nextUsageAt);
      data = await queue(sample ? "list" : op, value);
      if (sample) nextUsageAt = Date.now() + 5 * 60_000;
    } catch {
      if (op === "list" || op === "poll" || op === "page") nextUsageAt = 0;
    }
    if (!win.isDestroyed())
      await wc.executeJavaScript(
        `window.queueResult(${JSON.stringify(op)},${JSON.stringify(data)},${data === null})`,
      );
  }
  let ticks = 0;
  const timer = setInterval(async () => {
    if (win.isDestroyed() || polling) return;
    polling = true;
    try {
      const page = await wc.executeJavaScript(
        ++ticks % 10 === 0 ? "window.queuePage()" : "window.queuePage(true)",
      );
      if (!page) return;
      await handleQueue("poll", String(page));
    } catch {
      /* Window closed. */
    } finally {
      polling = false;
    }
  }, 3000);
  win.once("closed", () => clearInterval(timer));
  win.on("page-title-updated", (event, title) => {
    event.preventDefault();
    if (title.startsWith("queue:")) {
      const [, op, value] = title.split(":");
      if (
        [
          "list",
          "page",
          "preview",
          "cleanup-preview",
          "cleanup-confirm",
          "batch",
        ].includes(op)
      )
        void handleQueue(op, value).catch(() => undefined);
      return;
    }
    const action = title.split("-")[0];
    if (busy || !["test", "save", "restore"].includes(action)) return;
    busy = true;
    void (async () => {
      let ok = false;
      let message =
        action === "test"
          ? t("连接测试成功", "Connection successful")
          : action === "save"
            ? t("配置已保存", "Settings saved")
            : t("已完成", "Done");
      try {
        const form = formSchema.parse(
          await wc.executeJavaScript(
            "Object.fromEntries(new FormData(document.forms[0]))",
          ),
        );
        if (win.isDestroyed()) return;
        await run(action, form);
        if (action === "restore") {
          win.close();
          return;
        }
        ok = true;
      } catch (error) {
        message =
          action === "save"
            ? t(
                "保存失败，请检查配置和权限",
                "Save failed. Check settings and permissions.",
              )
            : t(
                "操作失败，请检查配置、权限或网络",
                "Check configuration, permissions or network.",
              );
        const reasons: Record<string, string> = {
          configuration: t(
            "请检查 HTTPS 接口地址、密钥和表格链接",
            "Check the HTTPS endpoint, key and table link.",
          ),
          local: t(
            "本地服务不可用，请检查登录状态和工作区权限",
            "Check local service access and workspace permissions.",
          ),
          table: t("表格链接缺少有效的表格标识", "Invalid table link"),
          auth: t(
            "认证失败，请检查密钥或访问权限",
            "Check credentials and access permissions.",
          ),
          network: t(
            "网关请求失败，请检查网络和接口地址",
            "Check the network and gateway address.",
          ),
          feishu_1254302: t(
            "飞书拒绝访问（1254302）。请确认 Qdify 使用的飞书应用或账号有该数据表的读取权限，并检查高级权限设置。",
            "Feishu denied access (1254302). Check the Qdify app or account’s read access to this table, including advanced permissions.",
          ),
          gateway: t(
            "读取表格时网关返回错误（gateway）",
            "The gateway could not read the table (gateway).",
          ),
          rate_limited: t(
            "请求过于频繁，请稍后再试",
            "Rate limited. Try again later.",
          ),
          response: t("无法识别网关响应", "Invalid gateway response"),
        };
        if (
          action === "test" &&
          error instanceof Error &&
          (error instanceof TypeError || error.name === "TimeoutError")
        )
          message = reasons.network;
        if (error instanceof Error && Object.hasOwn(reasons, error.message))
          message = reasons[error.message];
      }
      if (!win.isDestroyed())
        await wc.executeJavaScript(
          `window.finishAction(${JSON.stringify(action)},${ok},${JSON.stringify(message)})`,
        );
    })()
      .finally(() => {
        busy = false;
      })
      .catch(() => undefined);
  });
  win.show();
  void handleQueue("list", "1").catch(() => undefined);
  return () => {
    if (!win.isDestroyed()) win.destroy();
  };
}
