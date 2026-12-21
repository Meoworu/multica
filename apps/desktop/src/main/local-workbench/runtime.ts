import { setTimeout as delay } from "node:timers/promises";
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { lstat, readFile, realpath, rm, symlink } from "node:fs/promises";
import { homedir } from "node:os";
import { join } from "node:path";
import { assertNoBackups } from "./removal";
import { installation, privateDir, exists } from "./installation";
import { DockerNotReady, LocalDocker } from "./docker";
import { writePrivateJSON } from "./config";

const execute = promisify(execFile);
export function runtimeEnv(home: string, tools: string) {
  return {
    HOME: home, COLIMA_HOME: join(home, "c"), LIMA_HOME: join(home, "l"), DOCKER_CONFIG: join(home, "d"),
    PATH: join(tools, "bin") + ":/usr/bin:/bin:/usr/sbin:/sbin", LANG: "en_US.UTF-8"
  };
}
export function runtimeArgs(profile: string, shared: string, disk: string | undefined, fresh: boolean) {
  if (/[,:\r\n"]/.test(shared)) throw new Error("Unsupported sharing path. Check the local data directory.");
  return ["start", "--profile", profile, "--runtime", "docker", "--activate=false", "--ssh-config=false",
    "--vm-type", "vz", "--mount-type", "virtiofs", "--mount", shared + ":w", ...(fresh && disk ? ["--disk-image", disk] : []),
    // Resolve Lima's bootstrap hostname locally even when the host DNS is offline.
    ...(fresh ? ["--dns-host", "lima-colima-" + profile + "=127.0.1.1", "--cpu", "2", "--disk", "30", "--memory", "4"] : [])];
}
class MachinePending extends Error {}

export function profileState(output: string, profile: string) {
  if (!output.trim()) return "absent";
  const item: unknown = JSON.parse(output);
  if (!item || typeof item !== "object" || !("name" in item) || item.name !== profile)
    throw new Error("Unexpected local machine name. Check ownership before retrying.");
  if (!("status" in item) || typeof item.status !== "string")
    throw new Error("Invalid local machine status.");
  if (item.status !== "Running" && item.status !== "Stopped")
    throw new MachinePending("Local machine status is not ready.");
  return item.status;
}

export async function waitForReadiness<T>(
  probe: (signal: AbortSignal) => Promise<T>, cancel: AbortSignal,
  progress: (message: string) => void, label: string,
) {
  const signal = AbortSignal.any([cancel, AbortSignal.timeout(30_000)]);
  for (;;) {
    try {
      signal.throwIfAborted();
      return await probe(signal);
    } catch (error) {
      cancel.throwIfAborted();
      if (signal.aborted) throw new Error(label + " timed out.");
      if (!(error instanceof MachinePending || error instanceof DockerNotReady)) throw error;
      progress("Waiting for " + label);
      await delay(2000, undefined, { signal }).catch(() => {
        cancel.throwIfAborted();
        throw new Error(label + " timed out.");
      });
    }
  }
}

export async function startMachine(
  state: ReturnType<typeof profileState>, prepare: () => Promise<string>,
  start: (disk: string | undefined, signal: AbortSignal) => Promise<void>, cancel: AbortSignal,
) {
  cancel.throwIfAborted();
  const disk = state === "absent" ? await prepare() : undefined;
  cancel.throwIfAborted();
  const signal = AbortSignal.any([cancel, AbortSignal.timeout(120_000)]);
  if (state !== "Running") await start(disk, signal);
  return signal;
}

export async function createRuntime(base: string, tools: string) {
  const owner = await installation(base);
  const { profile, id, shared } = owner;
  // Lima control sockets need a short persistent path on macOS.
  const parent = join(homedir(), ".multica-local");
  const home = join(parent, id);
  await privateDir(parent);
  const marker = join(home, "owner.json");
  if (!await exists(home)) {
    await privateDir(home);
    await writePrivateJSON(marker, { id, dir: owner.dir });
  }
  async function verify() {
    await privateDir(home);
    const record = JSON.parse(await readFile(marker, "utf8"));
    if (record?.id !== id || record.dir !== owner.dir) throw new Error("Local machine ownership changed.");
  }
  await verify();
  const env = runtimeEnv(home, tools);
  const socket = join(env.COLIMA_HOME, profile, "docker.sock");
  if (Buffer.byteLength(join(env.LIMA_HOME, "colima-" + profile, "ssh.sock.1234567890123456")) >= 104) throw new Error("Home directory path too long for local sockets.");
  for (const path of [env.COLIMA_HOME, env.LIMA_HOME, env.DOCKER_CONFIG]) await privateDir(path);
  const plugins = join(env.DOCKER_CONFIG, "cli-plugins");
  await privateDir(plugins);
  const plugin = join(plugins, "docker-compose");
  if (await exists(plugin)) {
    if (!(await lstat(plugin)).isSymbolicLink()) throw new Error("Unexpected local Compose plugin.");
    await rm(plugin);
  }
  await symlink(join(tools, "bin", "docker-compose"), plugin);
  const docker = new LocalDocker(join(tools, "bin", "docker"), "colima-" + profile, env);
  async function run(args: string[], signal?: AbortSignal) {
    await verify();
    try {
      return (await execute(join(tools, "bin", "colima"), args, { env, timeout: 120_000, signal })).stdout.trim();
    } catch {
      if (signal?.reason?.name === "TimeoutError") throw new Error("Local machine timed out after 120 seconds. Retry Start.");
      throw new Error("Local machine " + args[0] + " failed. Check virtualization permissions and free space, then retry.");
    }
  }
  const state = async () => profileState(await run(["list", "--json"]), profile);
  async function stop() {
    const current = await state();
    if (current === "Running") await run(["stop", "--profile", profile]);
    if (await state() !== (current === "absent" ? "absent" : "Stopped")) throw new Error("Local machine did not stop. Retry Stop.");
    await owner.phase("stopped");
  }
  return {
    stop, state, home, installationId: owner.id,
    async start(prepare: () => Promise<string>, cancel: AbortSignal, progress: (message: string) => void) {
      let seen = false;
      const current = await waitForReadiness(async signal => {
        const output = await run(["list", "--json"], signal);
        if (seen && !output) throw new Error("Local machine disappeared. Check ownership before retrying.");
        seen = true;
        return profileState(output, profile);
      }, cancel, progress, "local machine status");
      const signal = await startMachine(current, prepare, async (disk, deadline) => {
        progress("Starting the dedicated local machine");
        await run(runtimeArgs(profile, shared, disk, current === "absent"), deadline);
      }, cancel);
      signal.throwIfAborted();
      await waitForReadiness(async () => {
        const entry = await lstat(socket).catch(error => {
          if (error.code === "ENOENT") throw new MachinePending();
          throw error;
        });
        if (!entry.isSocket() || await realpath(socket) !== socket) throw new Error("Invalid private engine socket.");
      }, signal, progress, "local machine socket");
      const address = "unix://" + socket;
      const inspect = ["context", "inspect", docker.context, "--format", "{{.Endpoints.docker.Host}}"];
      let host;
      try { host = await docker.run(inspect, 10_000, signal); }
      catch {
        await docker.run(["context", "create", docker.context, "--docker", "host=" + address], 10_000, signal);
        host = await docker.run(inspect, 10_000, signal);
      }
      if (host !== address) throw new Error("Refusing an unrelated Docker context.");
      const arch = await waitForReadiness(deadline =>
        docker.run(["info", "--format", "{{.OSType}}/{{.Architecture}}"], 5000, deadline), signal, progress, "local machine Docker engine");
      if (!["linux/aarch64", "linux/arm64"].includes(arch)) throw new Error("Local machine must run Linux ARM64.");
      await docker.run(["compose", "version"], 10_000, signal);
      await owner.phase("ready");
      return docker;
    },
    async remove() {
      await assertNoBackups(home);
      await assertNoBackups(owner.dir);
      await stop();
      if (await state() !== "absent") await run(["delete", "--profile", profile, "--force", "--data"]);
      if (await state() !== "absent") throw new Error("Machine removal incomplete.");
      await verify();
      await rm(home, { recursive: true });
    },
  };
}
