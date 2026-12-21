import { execFile, spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { promisify } from "node:util";

const execute = promisify(execFile);

export class DockerNotReady extends Error {}

export function dockerInfoError(error: unknown): Error {
  const { stderr, code, killed } = (error ?? {}) as { stderr?: string; code?: string; killed?: boolean };
  if (code === "EACCES" || code === "EPERM" || /permission denied|operation not permitted/i.test(stderr ?? "")) {
    return new Error("Docker access denied. Check local permissions.");
  }
  if (killed || /cannot connect to the docker daemon|connection refused|connection reset by peer|dial unix .*no such file or directory|context deadline exceeded/i.test(stderr ?? "")) {
    return new DockerNotReady("Docker is not ready.");
  }
  return new Error("Docker engine check failed. Check the local runtime installation.");
}

export class LocalDocker {
  constructor(readonly executable: string, readonly context: string, private readonly env: NodeJS.ProcessEnv = {}) {}

  async run(args: string[], timeout = 120_000, signal?: AbortSignal): Promise<string> {
    try {
      const { stdout } = await execute(this.executable, ["--context", this.context, ...args], {
        env: this.env, timeout, signal, maxBuffer: 8 * 1024 * 1024,
      });
      return stdout.trim();
    } catch (error) {
      signal?.throwIfAborted();
      if (args[0] === "info") throw dockerInfoError(error);
      throw new Error(`Local Docker operation failed: ${args[0]}. Check the local environment and local disk capacity.`);
    }
  }

  stream(args: string[]): ChildProcessWithoutNullStreams {
    return spawn(this.executable, ["--context", this.context, ...args], {
      env: this.env, stdio: ["pipe", "pipe", "pipe"],
    });
  }
}
