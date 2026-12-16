// @vitest-environment node
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ResourceScheduler } from "./resource-scheduler";

const hour = 3600_000;
const ready = { pending: undefined as unknown, id: "sub", revision: 1, auto_update: true, authorized: true };
function setup() {
  const ops = {
    enabled: vi.fn(() => true),
    workspaces: vi.fn(async () => ["one", "two"]),
    subscriptions: vi.fn(async () => [ready, { ...ready, id: "paused", auto_update: false },
      { ...ready, id: "other", authorized: false }]),
    check: vi.fn(async (_workspace: string, _id: string, _revision: number) => ({ state: "applied" })),
    notify: vi.fn(),
  };
  return { ...ops, scheduler: new ResourceScheduler(ops) };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-01-01"));
});
afterEach(() => vi.useRealTimers());

it("checks authorized subscriptions across workspaces on start and every six hours", async () => {
  const f = setup();
  f.scheduler.start();
  await vi.advanceTimersByTimeAsync(0);
  expect(f.check.mock.calls).toEqual([["one", "sub", 1], ["two", "sub", 1]]);
  expect(f.notify).toHaveBeenCalledTimes(2);
  f.check.mockResolvedValue({ state: "unchanged" });
  await vi.advanceTimersByTimeAsync(6 * hour - 1);
  expect(f.check).toHaveBeenCalledTimes(2);
  await vi.advanceTimersByTimeAsync(1);
  expect(f.check).toHaveBeenCalledTimes(4);
  expect(f.notify).toHaveBeenCalledTimes(2);
  f.scheduler.stop();
  await vi.advanceTimersByTimeAsync(6 * hour);
  expect(f.check).toHaveBeenCalledTimes(4);
});

it("coalesces multiple overdue periods after offline and sleep", async () => {
  const f = setup();
  f.enabled.mockReturnValue(false);
  f.scheduler.start();
  await vi.advanceTimersByTimeAsync(13 * hour);
  expect(f.workspaces).not.toHaveBeenCalled();
  f.enabled.mockReturnValue(true);
  await vi.advanceTimersByTimeAsync(60_000);
  expect(f.workspaces).toHaveBeenCalledTimes(1);
  vi.setSystemTime(Date.now() + 13 * hour);
  await vi.advanceTimersByTimeAsync(60_000);
  expect(f.workspaces).toHaveBeenCalledTimes(2);
  f.scheduler.stop();
});

it("does not submit results from a replaced session or a stopped workbench", async () => {
  const f = setup();
  f.workspaces.mockImplementationOnce(async () => {
    f.scheduler.stop();
    return ["stale"];
  });
  f.scheduler.start();
  await vi.advanceTimersByTimeAsync(0);
  expect(f.check).not.toHaveBeenCalled();
  f.scheduler.start();
  f.check.mockImplementation(async () => {
    f.enabled.mockReturnValue(false);
    return { state: "applied" };
  });
  await vi.advanceTimersByTimeAsync(0);
  expect(f.notify).not.toHaveBeenCalled();
  f.scheduler.stop();
});

it("isolates rejected workspaces and skips unresolved decisions", async () => {
  const f = setup();
  f.subscriptions.mockRejectedValueOnce(new Error("not admin")).mockResolvedValue([{ ...ready, pending: {} }]);
  f.scheduler.start();
  await vi.advanceTimersByTimeAsync(0);
  expect(f.subscriptions).toHaveBeenCalledTimes(2);
  expect(f.check).not.toHaveBeenCalled();
  f.scheduler.stop();
});
