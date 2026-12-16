import { strict as assert } from "node:assert";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { extractFile } from "@electron/asar";
import { runInNewContext } from "node:vm";

// Exercise the built CJS entry with only the Electron sandbox API it needs.
// Bundling Electron's npm installer would fail here before exposing either bridge.
export async function verifyLocalPreload(file) {
  return verifyBridge(await readFile(file, "utf8"));
}

export async function verifyPackagedWorkbench(archive, output) {
  for (const entry of ["main/index.mjs", "preload/local.cjs"]) {
    const packed = extractFile(archive, "out-local/" + entry);
    if (!packed.equals(await readFile(join(output, entry)))) {
      throw new Error("Packaged workbench differs from build: " + entry);
    }
    if (entry === "preload/local.cjs") await verifyBridge(packed.toString("utf8"));
  }
}

async function verifyBridge(source) {
  const exposed = new Map();
  const calls = [];
  runInNewContext(source, {
    process: { isMainFrame: true },
    location: { protocol: "http:", hostname: "127.0.0.1" },
    require(name) {
      assert.equal(name, "electron");
      return {
        contextBridge: { exposeInMainWorld: (key, api) => exposed.set(key, api) },
        ipcRenderer: { invoke: async (...args) => { calls.push(args); } },
      };
    },
  }, { timeout: 1000 });
  await exposed.get("desktopAPI").pickDirectory();
  const offline = await exposed.get("daemonAPI").getStatus();
  assert.equal(offline?.state, "disconnected");
  assert.deepEqual(calls, [["local:invoke", "pick", undefined], ["local:invoke", "status", undefined]]);
}
