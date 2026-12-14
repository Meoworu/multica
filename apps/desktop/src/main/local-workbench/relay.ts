import { createServer, type Server, type Socket } from "node:net";
import type { LocalDocker } from "./docker";

export interface LoopbackRelay {
  port: number;
  close(): Promise<void>;
}

export async function createLoopbackRelay(options: {
  port: number;
  webPort: number;
  target: "api" | "web";
  container: string;
  docker: Pick<LocalDocker, "stream">;
}): Promise<LoopbackRelay> {
  const sockets = new Set<Socket>();
  const server: Server = createServer((socket) => {
    if (sockets.size >= 128) { socket.destroy(); return; }
    sockets.add(socket);
    socket.once("close", () => sockets.delete(socket));
    socket.on("error", () => socket.destroy());
    socket.setTimeout(5_000, () => socket.destroy());
    let header = Buffer.alloc(0);
    const accept = (data: Buffer) => {
      header = Buffer.concat([header, data]);
      const end = header.indexOf("\r\n\r\n");
      if (end < 0 && header.length <= 16_384) return;
      socket.off("data", accept);
      if (end < 0 || end > 16_384) { socket.destroy(); return; }
      const fields = header.subarray(0, end).toString("latin1").split("\r\n");
      const hosts = fields.filter((line) => /^host:/i.test(line));
      const origins = fields.filter((line) => /^origin:/i.test(line));
      const origin = `http://127.0.0.1:${options.webPort}`;
      const host = `127.0.0.1:${options.port || (server.address() as { port: number }).port}`;
      if (hosts.length !== 1 || hosts[0].slice(5).trim() !== host ||
          origins.length > 1 || (origins.length === 1 && origins[0].slice(7).trim() !== origin)) {
        socket.end("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
        return;
      }
      socket.pause();
      const child = options.docker.stream(["exec", "-i", options.container, "/app/local_workbench", "relay", options.target]);
      child.stderr.resume();
      const cleanup = () => { if (!child.killed) child.kill("SIGTERM"); };
      socket.once("close", cleanup);
      child.once("error", () => socket.destroy());
      child.stdin.on("error", () => socket.destroy());
      child.stdout.on("error", () => socket.destroy());
      child.once("close", () => socket.destroy());
      child.stdout.pipe(socket);
      child.stdin.write(header);
      socket.pipe(child.stdin);
      socket.setTimeout(5 * 60_000);
      socket.resume();
    };
    socket.on("data", accept);
  });
  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(options.port, "127.0.0.1", () => {
      server.off("error", reject);
      resolve();
    });
  });
  return {
    port: (server.address() as { port: number }).port,
    close: async () => {
      for (const socket of sockets) socket.destroy();
      await new Promise<void>((resolve) => server.close(() => resolve()));
    },
  };
}
