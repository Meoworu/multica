import { readFile } from "node:fs/promises";
import { z } from "zod";
import { writePrivateJSON } from "./config";

const entry = z.object({
  time: z.string().datetime(),
  event: z.enum(["start","exit","retry","isolation","directory","failure"]),
  reason: z.enum(["missing","denied","unauthorized","query","task_not_visible","cleanup","start_failed","offline","auth"]).optional(),
  id: z.string().uuid().optional(),
  attempts: z.number().int().optional(),
  code: z.number().int().nullable().optional(),
});

export class Diagnostics {
  private queue = Promise.resolve();
  failed = false;
  constructor(private file: string) {}

  flush() { return this.queue; }

  async read() {
    const raw = await readFile(this.file,"utf8").catch(error => {
      if (error.code === "ENOENT") return "[]";
      throw error;
    });
    return entry.array().parse(JSON.parse(raw));
  }

  record(input: Omit<z.infer<typeof entry>,"time">) {
    this.queue = this.queue.then(async () => {
      const row = entry.parse({...input,time:new Date().toISOString()});
      const rows = await this.read();
      if (row.event === "isolation" && rows.some(r => r.event === row.event && r.id === row.id)) return;
      await writePrivateJSON(this.file,[...rows.slice(-199),row]);
    }).catch(() => { this.failed = true; });
    return this.queue;
  }
}
