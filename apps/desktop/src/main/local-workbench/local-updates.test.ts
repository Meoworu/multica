// @vitest-environment node
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, it, vi } from "vitest";
import { LocalUpdates, type UpdateState } from "./local-updates";
import { readUpdateState, saveUpdateState } from "./online";
import type { CheckResult } from "./local-releases";

const version = "0.16.0-local.100";
const url = `https://github.com/Meoworu/multica/releases/download/local-v${version}/multica-local-${version}-mac-arm64.dmg`;
const available: CheckResult = { kind: "available", candidate: { version, url, summary: "https://example.org" } };
function setup(state: UpdateState = { onboardingDone: true }, now = 1000) {
  const options = {
    version: "0.16.0-local.99", zh: true, now: () => now,
    check: vi.fn(async (): Promise<CheckResult> => available),
    prompt: vi.fn(async (): Promise<number> => 2),
    enable: vi.fn(async () => {}), save: vi.fn(async (_state: UpdateState) => {}),
    open: vi.fn(async () => {}),
  };
  return { ...options, updates: new LocalUpdates(options, state) };
}
it("asks only once, honors default off and checks manually without changing preferences", async () => {
  const a = setup({});
  a.prompt.mockResolvedValueOnce(1);
  await a.updates.start(false);
  await a.updates.start(false);
  expect(a.prompt).toHaveBeenCalledOnce();
  expect(a.check).not.toHaveBeenCalled();
  expect(a.save).toHaveBeenCalledWith({ onboardingDone: true });
  await a.updates.manual();
  expect(a.check).toHaveBeenCalledOnce();
  expect(a.enable).not.toHaveBeenCalled();
});
it("checks once on opt-in and skips onboarding for previous consent", async () => {
  for (const enabled of [true, false]) {
    const a = setup({});
    a.prompt.mockResolvedValueOnce(enabled ? 2 : 0);
    await a.updates.start(enabled);
    await a.updates.start(enabled);
    expect(a.check).toHaveBeenCalledOnce();
    expect(a.enable).toHaveBeenCalledTimes(enabled ? 0 : 1);
    expect(a.prompt).toHaveBeenCalledTimes(enabled ? 1 : 2);
  }
});
it("merges checks, preserves manual feedback, and ignores cancelled responses", async () => {
  const a = setup();
  a.check.mockResolvedValue({ kind: "current" });
  await Promise.all([a.updates.start(true), a.updates.manual()]);
  expect(a.check).toHaveBeenCalledOnce();
  expect(a.prompt).toHaveBeenCalledOnce();
  const b = setup();
  const pending = b.updates.start(true);
  b.updates.cancel();
  await pending;
  expect(b.prompt).not.toHaveBeenCalled();
});
it("snoozes per version until the exact deadline, except for manual checks", async () => {
  const a = setup();
  a.prompt.mockResolvedValueOnce(1);
  await a.updates.start(true);
  expect(a.save).toHaveBeenCalledWith({ onboardingDone: true, snoozedUntil: { [version]: 86401000 } });
  for (const [target, until, calls] of [[version, 1001, 0], [version, 1000, 1], ["0.16.0-local.99", 1001, 1]] as const) {
    const b = setup({ onboardingDone: true, snoozedUntil: { [target]: until } });
    await b.updates.start(true);
    expect(b.prompt).toHaveBeenCalledTimes(calls);
    await b.updates.manual();
    expect(b.prompt).toHaveBeenCalledTimes(calls + 1);
  }
});
it("reports a write failure without enabling automatic checks", async () => {
  const a = setup({});
  a.prompt.mockResolvedValueOnce(0);
  a.enable.mockRejectedValueOnce(new Error("write"));
  await a.updates.start(false);
  expect(a.check).not.toHaveBeenCalled();
  expect(a.prompt).toHaveBeenCalledTimes(2);
});
it("validates persisted state and ignores broken pairs", async () => {
  const root = await mkdtemp(join(tmpdir(), "updates-"));
  try {
    await writeFile(join(root, "update-state.json"), "{");
    expect(await readUpdateState(root)).toEqual({});
    await saveUpdateState(root, { onboardingDone: true, snoozedUntil: { bad: Date.now() + 99999, [version]: 999 } });
    expect(await readUpdateState(root)).toEqual({ onboardingDone: true });
  } finally { await rm(root, { recursive: true, force: true }); }
});

it("opens the exact displayed installer once even when a later release appears", async () => {
  const a = setup();
  a.prompt.mockImplementationOnce(async () => {
    expect(a.open).not.toHaveBeenCalled();
    a.check.mockResolvedValue({ kind: "current" });
    return 0;
  });
  await Promise.all([a.updates.manual(), a.updates.manual()]);
  expect(a.check).toHaveBeenCalledOnce();
  expect(a.open).toHaveBeenCalledExactlyOnceWith(url);
  expect(a.prompt).toHaveBeenLastCalledWith(expect.objectContaining({ message: expect.stringContaining("任务结束") }), expect.anything());
});
it("allows rechecking when opening the browser fails", async () => {
  const a = setup();
  a.prompt.mockResolvedValueOnce(0).mockResolvedValueOnce(0);
  a.open.mockRejectedValueOnce(new Error("browser"));
  await a.updates.manual();
  expect(a.open).toHaveBeenCalledOnce();
  expect(a.check).toHaveBeenCalledTimes(2);
});
it("does not follow arbitrary URLs or open a browser on close", async () => {
  const a = setup();
  await a.updates.manual();
  a.check.mockResolvedValue({ kind: "available", candidate: { version, url: "https://example.org", summary: "" } });
  a.prompt.mockResolvedValueOnce(0);
  await a.updates.manual();
  expect(a.open).not.toHaveBeenCalled();
});
it("cancels automatic checks on opt-out and keeps manual checks independent", async () => {
  const a = setup();
  const pending = a.updates.start(true);
  await a.updates.changed(false);
  await pending;
  expect(a.prompt).not.toHaveBeenCalled();
  await a.updates.manual();
  expect(a.prompt).toHaveBeenCalledOnce();
});

it("keeps offline startup silent and retries only on a manual request", async () => {
  const a = setup();
  a.check.mockResolvedValue({ kind: "unavailable" });
  await a.updates.start(true);
  expect(a.prompt).not.toHaveBeenCalled();
  a.prompt.mockResolvedValueOnce(0).mockResolvedValueOnce(1);
  await a.updates.manual();
  expect(a.check).toHaveBeenCalledTimes(3);
  expect(a.open).not.toHaveBeenCalled();
});

it("keeps snooze in memory when the disk write fails", async () => {
  const a = setup();
  a.save.mockRejectedValueOnce(new Error("disk"));
  a.prompt.mockResolvedValueOnce(1);
  await a.updates.manual();
  await a.updates.start(true);
  expect(a.prompt).toHaveBeenCalledTimes(2);
  expect(a.open).not.toHaveBeenCalled();
});

it("retains independent deadlines across restarts, including a withdrawn newer release", async () => {
  const root = await mkdtemp(join(tmpdir(), "updates-"));
  const now = Date.now();
  try {
    await writeFile(join(root, "update-state.json"), JSON.stringify({
      onboardingDone: true, snoozeVersion: version, snoozeUntilMs: now + 3600000,
    }));
    const newer = "0.16.0-local.101";
    for (const [target, expected] of [[version, 0], [newer, 1], [version, 0], [newer, 0]] as const) {
      const a = setup(await readUpdateState(root), now);
      a.check.mockResolvedValue({ kind: "available", candidate: { version: target, url: "", summary: "" } });
      a.prompt.mockResolvedValueOnce(1);
      a.save.mockImplementation(state => saveUpdateState(root, state));
      await a.updates.start(true);
      expect(a.prompt).toHaveBeenCalledTimes(expected);
    }
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});
