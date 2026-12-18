import type { LocalRelease } from "./config";
import type { LocalManager } from "./manager";
import { backup } from "./backup";
import { restore } from "./restore";

// The caller holds manager.exclusive for the entire snapshot-to-activation window.
export async function upgrade(manager: LocalManager, destination: string, release: LocalRelease): Promise<void> {
  if (manager.state === "stopped") await manager.start();
  await manager.prepare(release);
  const previous = manager.instance;
  try {
    await backup(manager, destination, false);
    await restore(manager, destination, release, { upgrade: true });
  } catch (error) {
    // restore handles staging failures; its preflight can also fail before it
    // enters that recovery block, while the snapshot's write pause is still held.
    if (manager.instance.id === previous.id && manager.state !== "ready" && !manager.needsRecovery) await manager.start();
    throw error;
  }
}
