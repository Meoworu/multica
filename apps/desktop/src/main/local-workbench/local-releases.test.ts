// @vitest-environment node
import { expect, it, vi } from "vitest";
import { checkReleases } from "./local-releases";

const current = "0.16.0-local.99";
function release(version = "0.16.0-local.100") {
  const name = `multica-local-${version}-mac-arm64.dmg`;
  const tag = "local-v" + version;
  return {
    tag_name: tag, draft: false, prerelease: false, published_at: "2026-12-18T00:00:00Z",
    body: "[link](https://example.org)",
    assets: [{ name, state: "uploaded", browser_download_url: `https://github.com/Meoworu/multica/releases/download/${tag}/${name}` }],
  };
}
const next = { Link: '<https://example.org/wrong>; rel="next"' };
function run(...pages: Response[]) {
  const request = vi.fn(async () => pages.shift()!);
  return { request, result: checkReleases(current, new AbortController().signal, request) };
}
it.each([
  ["same", release(current), "current"],
  ["older", release("0.16.0-local.9"), "current"],
  ["prerelease", { ...release(), prerelease: true }, "noRelease"],
  ["draft", { ...release(), draft: true }, "noRelease"],
  ["other tag", { ...release(), tag_name: "v1.2.3" }, "noRelease"],
  ["malformed", release("1.2.3-local.1-beta"), "invalidTag"],
  ["missing", { ...release(), assets: [] }, "invalidAsset"],
  ["duplicate", { ...release(), assets: [...release().assets, ...release().assets] }, "invalidAsset"],
  ["wrong architecture", { ...release(), assets: [{ ...release().assets[0], name: "multica-local-0.16.0-local.100-mac-x64.dmg" }] }, "invalidAsset"],
  ["official", { ...release(), assets: [{ ...release().assets[0], browser_download_url: release().assets[0].browser_download_url.replace("Meoworu","multica-ai") }] }, "invalidAsset"],
] as const)("rejects %s", async (_, item, kind) => {
  expect(await run(Response.json([item])).result).toEqual({ kind });
});
it("uses only pinned anonymous pages and selects numerically", async () => {
  const best = release("0.17.0-local.1");
  const { request, result } = run(Response.json([release()], { headers: next }), Response.json([best, release(current)]));
  expect(await result).toMatchObject({ kind: "available", candidate: { url: best.assets[0].browser_download_url } });
  expect(request).toHaveBeenCalledTimes(2);
  for (const page of [1, 2]) {
    expect(request).toHaveBeenNthCalledWith(page, "https://api.github.com/repos/Meoworu/multica/releases?per_page=100&page="+page, {
      credentials: "omit", redirect: "error", signal: expect.any(AbortSignal),
      headers: { Accept: "application/vnd.github+json", "User-Agent": "Multica-Local" },
    });
  }
});
it.each([403, 429, 302, 500])("discards partial results on HTTP %i", async status => {
  expect(await run(Response.json([release()], { headers: next }), new Response(null, { status })).result).toEqual({ kind: "unavailable" });
});
it("fails closed on invalid pages, timeouts and invalid current versions", async () => {
  const request = vi.fn(async () => { throw new Error("timeout"); });
  const signal = new AbortController().signal;
  expect(await checkReleases("dev", signal, request)).toEqual({ kind: "invalidCurrent" });
  expect(request).not.toHaveBeenCalled();
  expect(await checkReleases(current, signal, request)).toEqual({ kind: "unavailable" });
  expect(await run(Response.json({})).result).toEqual({ kind: "unavailable" });
});

it("selects the published local DMG among unrelated releases and mismatched builds", async () => {
  const valid = release("0.16.0-local.124");
  const broken = { ...release("0.16.0-local.125"), assets: valid.assets };
  const pages = run(Response.json([
    { ...release(), tag_name: "other-v1" }, { ...release("0.16.0-local.126"), prerelease: true },
    broken, { ...valid, body: null },
  ]));
  expect(await pages.result).toEqual({ kind: "available", candidate: {
    version: "0.16.0-local.124", summary: "",
    url: "https://github.com/Meoworu/multica/releases/download/local-v0.16.0-local.124/multica-local-0.16.0-local.124-mac-arm64.dmg",
  } });
  expect(await run(Response.json([broken, release(current)])).result).toEqual({ kind: "invalidAsset" });
});

it("does not report a current version after a later page times out", async () => {
  const request = vi.fn().mockResolvedValueOnce(Response.json([release(current)], { headers: next }))
    .mockRejectedValueOnce(new DOMException("timeout", "TimeoutError"));
  expect(await checkReleases(current, new AbortController().signal, request)).toEqual({ kind: "unavailable" });
  expect(request).toHaveBeenCalledTimes(2);
});
it("ignores body links and bounds release notes", async () => {
  const item = { ...release(), body: "\u202e" + "a".repeat(600) };
  const { result } = run(Response.json([item]));
  expect(await result).toMatchObject({ kind: "available", candidate: { summary: "a".repeat(500) } });
});
