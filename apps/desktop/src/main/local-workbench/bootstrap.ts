import { join } from "node:path";
import { createRuntime } from "./runtime";
import { diskImage } from "./disk-image";
import { verifyRuntime } from "./runtime-manifest";
import { finishRemoval, pendingRemoval } from "./removal";
import { exists } from "./installation";

export class Bootstrap {
  private machine?: Awaited<ReturnType<typeof createRuntime>>;
  private pending?: AbortController;
  constructor(private base: string, private resources: string, private progress: (message: string) => void) { }
  cancel() { this.pending?.abort(); }
  async start() {
    const controller = new AbortController();
    this.pending = controller;
    const tools = join(this.resources, "runtime");
    this.progress("Checking bundled tools");
    try {
      if (process.arch !== "arm64") throw new Error("An Apple silicon Mac is required.");
      const disk = await verifyRuntime(tools, process.getSystemVersion());
      controller.signal.throwIfAborted();
      this.machine = await createRuntime(this.base, tools);
      const path = await diskImage(join(this.base, "runtime"), disk, controller.signal, this.progress);
      controller.signal.throwIfAborted();
      this.progress("Starting the dedicated local machine");
      return await this.machine.start(path, controller.signal);
    } finally { this.pending = undefined; }
  }
  pendingRemoval() { return pendingRemoval(this.base); }
  finishRemoval() { return finishRemoval(this.base); }
  async legacy() {
    return await exists(join(this.base, "workbench")) && !await exists(join(this.base, "workbench-colima", "instance.json"));
  }
  async stop() { await this.machine?.stop(); }
  async remove() { await this.machine?.remove(); this.machine = undefined; }
}
