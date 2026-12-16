import { Agent, request } from "node:http";

// A dedicated direct agent prevents shell/system proxy settings from carrying
// local credentials or business metadata away from the loopback interface.
export async function localRequest(url: string, options: { method?: string; headers?: Record<string, string>; body?: string; timeout?: number } = {}): Promise<Response> {
  const target = new URL(url);
  if (target.protocol !== "http:" || target.hostname !== "127.0.0.1" || target.username || target.password) throw new Error("Only local HTTP services are permitted");
  return new Promise((resolve, reject) => {
    const agent = new Agent({ keepAlive: false });
    const operation = request(target, { method: options.method ?? "GET", headers: options.headers, agent }, (incoming) => {
      const chunks: Buffer[] = [];
      let size = 0;
      incoming.on("data", (chunk: Buffer) => {
        size += chunk.length;
        if (size > 16 * 1024 * 1024) operation.destroy(new Error("Unexpectedly large local bootstrap response"));
        else chunks.push(chunk);
      });
      incoming.on("error", reject);
      incoming.on("end", () => {
        const headers = new Headers();
        for (let index = 0; index < incoming.rawHeaders.length; index += 2) headers.append(incoming.rawHeaders[index], incoming.rawHeaders[index + 1]);
        const status = incoming.statusCode ?? 500;
        resolve(new Response([204, 205, 304].includes(status) ? null : Buffer.concat(chunks), { status, headers }));
      });
    });
    const timeout = setTimeout(() => operation.destroy(new Error("Local service request timed out")), options.timeout ?? 15_000);
    operation.on("error", reject);
    operation.once("close", () => { clearTimeout(timeout); agent.destroy(); });
    // Node does not automatically frame DELETE bodies. The revision must
    // reach the server for optimistic concurrency checks on removal.
    if (options.method === "DELETE" && options.body !== undefined) {
      operation.setHeader("Content-Length", Buffer.byteLength(options.body));
    }
    operation.end(options.body);
  });
}
