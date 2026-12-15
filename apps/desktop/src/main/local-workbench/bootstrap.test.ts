// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { createHash } from "node:crypto";
import { scratch } from "./runtime-fixtures.test-helper";
import { diskImage } from "./disk-image";
const disk = { url: "https://github.com/abiosoft/colima-core/releases/download/v1/test.raw.gz", bytes: 3, sha512: createHash("sha512").update("abc").digest("hex"), colima: "1" };
afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers(); });
it("reuses verified content offline", async () => {
  const dir = await scratch();
  const request = vi.fn(async () => new Response("abc"));
  vi.stubGlobal("fetch", request);
  const load = () => diskImage(dir, disk, new AbortController().signal, vi.fn());
  expect(await load()).toBe(await load());
  expect(request).toHaveBeenCalledOnce();
});
it("rejects foreign redirects and corrupted data before retry", async () => {
  const dir = await scratch();
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.redirect("https://example.org")).mockResolvedValueOnce(new Response("bad")));
  for (let i = 0; i < 2; i++) await expect(diskImage(dir, disk, new AbortController().signal, vi.fn())).rejects.toThrow();
});
it("cancels a stalled image request after 60 seconds", async () => {
  const dir = await scratch();
  vi.useFakeTimers();
  let ready!: () => void;
  const started = new Promise<void>(resolve => { ready = resolve; });
  vi.stubGlobal("fetch", vi.fn((_url, options: RequestInit) => new Promise((_resolve, reject) => {
    options.signal?.addEventListener("abort", () => reject(new Error("cancelled")));
    ready();
  })));
  const result = expect(diskImage(dir, disk, new AbortController().signal, vi.fn())).rejects.toThrow("60 seconds");
  await started;
  await vi.advanceTimersByTimeAsync(60_000);
  await result;
});
it("resets the idle deadline when bytes keep arriving", async () => {
  const dir = await scratch();
  vi.useFakeTimers();
  let ready!: () => void;
  const started = new Promise<void>(resolve => { ready = resolve; });
  let stream!: ReadableStreamDefaultController<Uint8Array>;
  vi.stubGlobal("fetch", vi.fn(async () => new Response(new ReadableStream({ start(controller) { stream = controller; ready(); } }))));
  let progress!: () => void;
  let received = new Promise<void>(resolve => { progress = resolve; });
  const result = diskImage(dir, disk, new AbortController().signal, message => { if (message.endsWith("%")) progress(); });
  await started;
  for (const char of "abc") {
    await vi.advanceTimersByTimeAsync(35_000);
    stream.enqueue(new TextEncoder().encode(char));
    await received;
    received = new Promise<void>(resolve => { progress = resolve; });
  }
  stream.close();
  await expect(result).resolves.toContain(".raw.gz");
});
