import { BrowserWindow } from "electron";
import { z } from "zod";
import { columns, type Preset } from "./task-metrics-gateway";

const formSchema = z.object({
  url: z.string().trim(),
  link: z.string().trim(),
  key: z.string().trim(),
  issue: z.string().trim(),
  enabled: z.literal("on").optional().transform(Boolean),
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
  settings: { enabled: boolean; history: boolean },
  config: Preset,
  status: unknown,
  run: (action: string, form: z.infer<typeof formSchema>) => Promise<void>,
) {
  const t = (cn: string, en: string) => (zh ? cn : en);
  const s = stats.parse(status);
  const win = new BrowserWindow({
    title: t("数据上报", "Task reporting"),
    width: 600,
    height: 770,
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
  const html = `<!doctype html><meta charset=utf-8><meta http-equiv="Content-Security-Policy" content="default-src 'none';style-src 'unsafe-inline';form-action 'none'">
 <style>body{font:14px/1.6 system-ui;margin:24px;color-scheme:light dark;background:Canvas;color:CanvasText}input:not([type=checkbox]){width:100%;padding:7px;box-sizing:border-box}label{display:block;margin:10px 0}button{padding:5px 12px;margin:6px 6px 0 0}output{display:block;margin-top:8px}small{opacity:.8}</style>
 <h2>${t("数据上报", "Task reporting")}</h2>
 <div id="state"></div>
 <details><summary>${t("任务汇总 · 23 个字段", "Task summary · 23 columns")}</summary>${columns.join(" · ")}</details>
 <form autocomplete=off>
 <label><input type=checkbox name=enabled>${t("首次待自测、完成或取消时上报，成功后不再更新", "Report once on pending self-test, completion or cancellation")}</label>
 <label><input type=checkbox name=history>${t("包含启用前未上报的本地任务", "Include earlier unsent tasks")}</label>
 <label>Qdify API <input name=url></label>
 <label>API Key <input name=key type=password autocomplete=new-password></label>
 <label><input type=checkbox name=clear>${t("清空 Key", "Clear key")}</label>
 <label>${t("飞书多维表格链接", "Feishu Base URL")}<input name=link></label>
 <small id=target></small><br>
 <button type=button id=test>${t("测试连接", "Test connection")}</button><button type=button id=restore>${t("恢复默认", "Restore defaults")}</button><button type=button id=save>${t("保存", "Save")}</button>
 <label>traceId<input name=issue></label><button type=button id=recheck>${t("重新核实", "Recheck")}</button>
 </form><output role=status></output>`;
  await win.loadURL("data:text/html;charset=utf-8," + encodeURIComponent(html));
  const last = s.last ? new Date(s.last).toLocaleString() : "—";
  const state = [
    settings.enabled && config.url && config.link && config.key
      ? t("已开启", "Enabled")
      : t("仅本地记录", "Local only"),
    t("待报", "Pending") + " " + s.pending,
    t("失败", "Failed") + " " + s.failed,
    t("待核实", "Uncertain") + " " + s.uncertain,
    t("最近成功", "Last sent") + " " + last,
    s.reason,
  ]
    .filter(Boolean)
    .join(" · ");
  await wc.executeJavaScript(`(()=>{
 const form=document.forms[0];
 Object.assign(form.elements.url,{value:${JSON.stringify(config.url)}});
 form.elements.link.value=${JSON.stringify(config.link)};
 form.elements.key.placeholder=${JSON.stringify(config.key ? "••••••••" : "")};
 form.elements.enabled.checked=${settings.enabled};form.elements.history.checked=${settings.history};
 document.getElementById("state").textContent=${JSON.stringify(state)};
 function target(){try{const u=new URL(form.elements.link.value);document.getElementById("target").textContent=u.hostname+" / "+(u.searchParams.get("table")||"—")}catch{document.getElementById("target").textContent="—"}}
 target();form.elements.link.oninput=target;
 form.onsubmit=e=>e.preventDefault();
 for(const button of document.querySelectorAll("button"))button.onclick=()=>{document.title=button.id+"-"+Date.now()};
 })()`);
  let busy = false;
  win.on("page-title-updated", (event, title) => {
    event.preventDefault();
    const action = title.split("-")[0];
    if (busy || !["test", "save", "restore", "recheck"].includes(action))
      return;
    busy = true;
    void (async () => {
      let message = t("已完成", "Done");
      try {
        const form = formSchema.parse(
          await wc.executeJavaScript(
            "Object.fromEntries(new FormData(document.forms[0]))",
          ),
        );
        if (win.isDestroyed()) return;
        await run(action, form);
        if (action === "save" || action === "restore") {
          win.close();
          return;
        }
      } catch {
        message = t(
          "操作失败，请检查配置、权限或网络",
          "Check configuration, permissions or network",
        );
      }
      if (!win.isDestroyed())
        await wc.executeJavaScript(
          `document.querySelector("output").textContent=${JSON.stringify(message)}`,
        );
    })()
      .finally(() => {
        busy = false;
      })
      .catch(() => undefined);
  });
  win.show();
  return () => {
    if (!win.isDestroyed()) win.destroy();
  };
}
