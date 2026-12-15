import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { setTimeout as wait } from "node:timers/promises";

export async function preflight(vm, disk, data, image) {
  const start = () => vm.start(disk, AbortSignal.timeout(120_000));
  const folder = join(data, "instances", "probe");
  await mkdir(folder, { recursive: true });
  const docker = await start();
  await docker.run(["pull", image], 600_000);
  await docker.run(["run", "-d", "--name", "probe", "--network", "none", "-e", "POSTGRES_HOST_AUTH_METHOD=trust",
    "--mount", "type=bind,src=" + folder + ",dst=/var/lib/postgresql/data", image]);
  async function sql(client, text) {
    for (let i = 0; i < 90; i++) {
      try {
        await client.run(["exec", "probe", "pg_isready", "-h", "127.0.0.1", "-U", "postgres"]);
        return client.run(["exec", "probe", "psql", "-U", "postgres", "-Atc", text]);
      } catch { await wait(1000); }
    }
    throw new Error("Database probe timed out");
  }
  await sql(docker, "CREATE TABLE probe AS SELECT 42 AS value");
  await docker.run(["kill", "probe"]);
  await vm.stop();
  const resumed = await start();
  await resumed.run(["start", "probe"]);
  assert.equal(await sql(resumed, "SELECT value FROM probe"), "42");
}
