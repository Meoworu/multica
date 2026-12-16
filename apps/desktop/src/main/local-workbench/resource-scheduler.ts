type Subscription = {
  id: string;
  revision: number;
  authorized: boolean;
  auto_update: boolean;
  pending?: unknown;
};

type Operations = {
  enabled(): boolean;
  workspaces(): Promise<string[]>;
  subscriptions(workspace: string): Promise<Subscription[]>;
  check(workspace: string, id: string, revision: number): Promise<{ state?: string }>;
  notify(): void;
};

const period = 6 * 3600_000;

export class ResourceScheduler {
  private timer?: ReturnType<typeof setInterval>;
  private generation = 0;
  private running = false;
  private due = 0;

  constructor(private operations: Operations) {}

  start() {
    if (this.timer) return;
    this.due = 0;
    this.timer = setInterval(() => void this.tick(), 30_000);
    this.timer.unref();
    void this.tick();
  }

  stop() {
    clearInterval(this.timer);
    this.timer = undefined;
    this.generation++;
    this.running = false;
  }

  private async tick() {
    const generation = this.generation;
    const active = () => generation === this.generation && this.operations.enabled();
    if (this.running || Date.now() < this.due || !active()) return;
    this.running = true;
    const next = Date.now() + period;
    try {
      const workspaces = await this.operations.workspaces();
      if (!active()) return;
      this.due = next;
      await Promise.allSettled(workspaces.map(async workspace => {
        const subscriptions = await this.operations.subscriptions(workspace);
        for (const subscription of subscriptions) {
          if (!active()) return;
          if (!subscription.authorized || !subscription.auto_update || subscription.pending) continue;
          const result = await this.operations.check(workspace, subscription.id, subscription.revision);
          if (active() && result.state === "applied") this.operations.notify();
        }
      }));
    } catch {
      // Retry the local workspace listing on the next tick. Remote operations
      // report failures through the subscription and keep their six-hour cadence.
    } finally {
      if (generation === this.generation) this.running = false;
    }
  }
}
