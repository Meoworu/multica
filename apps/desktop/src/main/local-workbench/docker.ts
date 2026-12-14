import { execFile, spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { access } from "node:fs/promises";
import { constants } from "node:fs";
import { homedir } from "node:os";
import { delimiter, join } from "node:path";
import { promisify } from "node:util";

const execute = promisify(execFile);

export class LocalDocker {
  constructor(readonly executable: string, readonly context: string) {}

  private environment(): NodeJS.ProcessEnv {
    return { HOME: homedir(), PATH: process.env.PATH, TMPDIR: process.env.TMPDIR };
  }

  async run(args: string[], timeout = 120_000): Promise<string> {
    try {
      const { stdout } = await execute(this.executable, ["--context", this.context, ...args], {
        env: this.environment(), timeout, maxBuffer: 8 * 1024 * 1024,
      });
      return stdout.trim();
    } catch {
      throw new Error(`Local Docker operation failed: ${args[0]}. Check Docker Desktop and local disk capacity.`);
    }
  }

  stream(args: string[]): ChildProcessWithoutNullStreams {
    return spawn(this.executable, ["--context", this.context, ...args], {
      env: this.environment(), stdio: ["pipe", "pipe", "pipe"],
    });
  }
}

export async function findLocalDocker(): Promise<LocalDocker> {
  if (process.env.DOCKER_HOST && !process.env.DOCKER_HOST.startsWith("unix://")) {
    throw new Error("A remote DOCKER_HOST is not supported. Select local Docker Desktop.");
  }
  const candidates = [
    join(homedir(), ".docker/bin/docker"), "/usr/local/bin/docker", "/opt/homebrew/bin/docker",
    ...(process.env.PATH ?? "").split(delimiter).filter(Boolean).map((part) => join(part, "docker")),
  ];
  for (const executable of [...new Set(candidates)]) {
    try { await access(executable, constants.X_OK); } catch { continue; }
    const { stdout } = await execute(executable, ["context", "show"], { timeout: 10_000 });
    const context = stdout.trim();
    const docker = new LocalDocker(executable, context);
    const endpoint = await docker.run(["context", "inspect", context, "--format", "{{json .Endpoints.docker.Host}}"]);
    const host: unknown = JSON.parse(endpoint);
    if (typeof host !== "string" || !host.startsWith("unix://")) {
      throw new Error("Only a local Unix-socket Docker context is supported.");
    }
    const platform = await docker.run(["info", "--format", "{{.OSType}}/{{.Architecture}}"], 15_000);
    if (platform !== "linux/aarch64" && platform !== "linux/arm64") {
      throw new Error("This local edition requires an Apple silicon Mac with a local ARM64 Docker engine.");
    }
    await docker.run(["compose", "version"], 15_000);
    return docker;
  }
  throw new Error("Install and start Docker Desktop with Compose, then retry.");
}
