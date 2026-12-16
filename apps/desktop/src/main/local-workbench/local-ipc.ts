import type { BrowserWindow, IpcMain } from "electron";
export function trusted(origin: string, url: string, main: boolean, current: number, received: number) {
  try {
    const target = new URL(url);
    return main && current === received && target.protocol === "http:" && target.hostname === "127.0.0.1" &&
      target.origin === origin && !target.username && !target.password;
  } catch { return false; }
}

export function bindLocalIPC(ipc: IpcMain, window: BrowserWindow, origin: () => string | undefined,
  action: (name: string, argument: unknown) => Promise<unknown>) {
  let generation = 0;
  window.webContents.on("did-start-navigation", (_event, _url, sameDocument, main) => {
    if (main && !sameDocument) generation++;
  });
  ipc.handle("local:invoke", async (event, name, argument) => {
    const issued = generation;
    const valid = () => !window.isDestroyed() && event.sender === window.webContents &&
      trusted(origin() ?? "", event.senderFrame?.url ?? "", event.senderFrame === window.webContents.mainFrame, generation, issued);
    if (!valid()) return;
    try {
      const result = await action(name, argument);
      return valid() ? result : undefined;
    } catch { throw new Error("Local operation unavailable"); }
  });
  window.once("closed", () => ipc.removeHandler("local:invoke"));
}
