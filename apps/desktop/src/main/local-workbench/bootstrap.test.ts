// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { readFile, symlink, unlink, writeFile } from "node:fs/promises";
import { offlineFixture } from "./runtime-fixtures.test-helper";
import { diskImage } from "./disk-image";

afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers(); vi.restoreAllMocks(); });

it("prepares offline beyond the machine deadline and ignores legacy partial downloads", async () => {
  const f = await offlineFixture({ partial: true });
  const request = vi.fn();
  vi.stubGlobal("fetch", request);
  vi.useFakeTimers({ toFake: ["Date"] });
  const progress = vi.fn(() => vi.setSystemTime(Date.now() + 121_000));
  const prepare = () => diskImage(f.dir, f.tools, f.disk, new AbortController().signal, progress);
  expect(await prepare()).toBe(f.target);
  expect(await readFile(f.target)).toEqual(f.image);
  expect(progress).toHaveBeenCalledWith(expect.stringContaining("100%"));
  expect(await prepare()).toBe(f.target);
  expect(request).not.toHaveBeenCalled();
});

it.each(["missing", "checksum", "link"])("rejects a %s packaged disk even with old cache", async failure => {
  const f = await offlineFixture({ cached: true });
  await unlink(f.source);
  if (failure === "link") await symlink(f.target, f.source);
  if (failure === "checksum") await writeFile(f.source, Buffer.alloc(f.image.length));
  await expect(diskImage(f.dir, f.tools, f.disk, new AbortController().signal, vi.fn())).rejects.toThrow(/reinstall/i);
  expect(await readFile(f.target)).toEqual(f.image);
});

it("does not publish an interrupted copy and permits retry", async () => {
  const f = await offlineFixture();
  const controller = new AbortController();
  await expect(diskImage(f.dir, f.tools, f.disk, controller.signal, message => {
    if (message.startsWith("Copying")) controller.abort();
  })).rejects.toThrow();
  await expect(readFile(f.target)).rejects.toMatchObject({ code: "ENOENT" });
  expect(await diskImage(f.dir, f.tools, f.disk, new AbortController().signal, vi.fn())).toBe(f.target);
});

it("reports insufficient space before copying", async () => {
  const f = await offlineFixture();
  await expect(diskImage(f.dir, f.tools, f.disk, new AbortController().signal, vi.fn(), async () => 0))
    .rejects.toThrow(/space/i);
});
