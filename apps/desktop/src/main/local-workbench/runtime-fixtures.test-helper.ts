import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach } from "vitest";

export async function scratch() {
  const path = await mkdtemp(join(tmpdir(), "local test-"));
  afterEachCleanup.add(path);
  return path;
}
const afterEachCleanup = new Set<string>();
afterEach(async () => {
  for (const path of afterEachCleanup) await rm(path, { recursive: true, force: true });
  afterEachCleanup.clear();
});
