// @vitest-environment node
import { expect, it } from "vitest";
import { normalizeResourceSource } from "./resource-source";

const source = { repository: "git@EXAMPLE.org:Org/App.git", branch: "feature/main" };

it.each([
  [source.repository, "ssh://git@example.org/Org/App.git"],
  ["ssh://User@EXAMPLE.org:22/Org/App.git", "ssh://User@example.org:22/Org/App.git"],
  ["https://EXAMPLE.org:443/Org/App.git", "https://example.org:443/Org/App.git"],
  ["ssh://localhost:2022/private/repo", "ssh://localhost:2022/private/repo"],
])("canonicalizes %s without losing identity", (repository, expected) => {
  const result = normalizeResourceSource({ ...source, repository });
  expect(result).toEqual({ ...source, repository: expected, directory: "multica" });
  expect(normalizeResourceSource(result)).toEqual(result);
});

it("preserves directory names with spaces", () => {
  expect(normalizeResourceSource({ ...source, directory: "my packs/" }).directory).toBe("my packs");
});

it.each([
  "https://user:secret@example.org/app", "https://user@host/app", "https://@host/app",
  "ssh://user:secret@host/app", "ssh://-host/app", "ssh://host:65536/app",
  "https://host/app?token=secret", "https://host/app#secret", "https://host/%2e%2e/app",
  "https://host/../app", "https://host/a//b", "git@host:../app", "git@host:",
  "/tmp/repo", "file:///tmp/repo", "ext::cmd", "git@host:/app\n", "https://host",
])("rejects invalid repository %# without exposing credentials", repository => {
  expect(() => normalizeResourceSource({ ...source, repository })).toThrow(/^Invalid resource repository$/);
});

it.each(["", "-", "-main", "HEAD", "a..b", "a@{b", "a/.b", "test.lock/foo", "ab.", "/a", "a/", "a//b", "a:b", "a b", "a~b", "a^b", "a?b", "a*b", "a[b", "a\\b", "a\tb"])(
  "rejects invalid branch %#", branch => {
    expect(() => normalizeResourceSource({ ...source, branch })).toThrow(/branch/);
  },
);

it.each(["../dir", "/dir", "bin/./pack", "bin//pack", "dir//", "dir/../pack", "dir\\pack", "C:/pkg", "dir\0"])(
  "rejects invalid directory %#", directory => {
    expect(() => normalizeResourceSource({ ...source, directory })).toThrow(/directory/);
  },
);
