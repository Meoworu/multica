import { execFile, spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { promisify } from "node:util";

const execute = promisify(execFile);

export class LocalDocker {
  constructor(readonly executable: string, readonly context: string, private readonly env: NodeJS.ProcessEnv = {}) {}

  async run(args: string[], timeout = 120_000, signal?: AbortSignal): Promise<string> {
    try {
      const { stdout } = await execute(this.executable, ["--context", this.context, ...args], {
        env: this.env, timeout, signal, maxBuffer: 8 * 1024 * 1024,
      });
      return stdout.trim();
    } catch {
      throw new Error(`Local Docker operation failed: ${args[0]}. Check the local environment and local disk capacity.`);
    }
  }

  stream(args: string[]): ChildProcessWithoutNullStreams {
    return spawn(this.executable, ["--context", this.context, ...args], {
      env: this.env, stdio: ["pipe", "pipe", "pipe"],
    });
  }
}
