import { contextBridge, ipcRenderer } from "electron";

if (process.isMainFrame && location.protocol === "http:" && location.hostname === "127.0.0.1") {
  const invoke = (name: string, value?: unknown) => ipcRenderer.invoke("local:invoke", name, value);
  const getStatus = async () => {
    const status = await invoke("status").catch(() => undefined);
    return status ?? { state: "disconnected", tools: [] };
  };
  contextBridge.exposeInMainWorld("desktopAPI", {
    resourceSubscription: (input: unknown) => invoke("resourceSubscription", input),
    pickDirectory: () => invoke("pick"),
    validateLocalDirectory: (path: string) => invoke("validate", path),
    confirmLocalDirectory: (project: string, path: string, mode: string) => invoke("confirm", {project,path,mode}),
    revokeLocalDirectory: (id: string) => invoke("revoke",id),
    cancelLocalDirectory: () => invoke("cancel"),
  });
  contextBridge.exposeInMainWorld("daemonAPI", {
    getStatus, recheck: () => invoke("recheck"), rescan: () => invoke("rescan"), workspace: (id: string) => invoke("workspace", id),
    onStatusChange(callback: (value: unknown) => void) {
      let active = true;
      let previous = "";
      let polling = false;
      const timer = setInterval(async () => {
        if (polling) return;
        polling = true;
        const value = await getStatus();
        polling = false;
        if (!active || previous === JSON.stringify(value)) return;
        previous = JSON.stringify(value);
        callback(value);
      }, 1500);
      return () => { active = false; clearInterval(timer); };
    },
  });
}
