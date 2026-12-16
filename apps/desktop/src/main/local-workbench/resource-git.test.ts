// @vitest-environment node
import { execFileSync, spawn } from "node:child_process";
import { access, readFile, symlink, unlink, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { beforeEach, expect, it, vi } from "vitest";
import { resourceFixture } from "./resource-fixtures.test-helper";
import { readGitHead, readGitPackage } from "./resource-git";

vi.mock("node:child_process", async importOriginal => {
  const actual = await importOriginal<typeof import("node:child_process")>();
  return { ...actual, spawn: vi.fn(actual.spawn) };
});

const source = { repository: "ssh://git@fixture.invalid/Org/Repo", branch: "main", directory: "multica" };
const signal = new AbortController().signal;
const script = "skills/fixture/scripts/read.cjs";

beforeEach(() => {
  vi.mocked(spawn).mockReset();
});

async function setup() {
  const fixture = await resourceFixture();
  const actual = await vi.importActual<typeof import("node:child_process")>("node:child_process");
  const calls: string[][] = [];
  const scratch = new Set<string>();
  const afterFetch = vi.fn();
  vi.mocked(spawn).mockImplementation((command, args, options) => {
    if (command !== "git" || !options?.cwd) throw new Error("Unexpected command");
    if (args.includes("rev-parse")) afterFetch();
    scratch.add(String(options.cwd));
    calls.push([...args]);
    // Replace the transport only at the process boundary. No host configuration or network.
    const remote = args.includes("fetch") || (args.includes("ls-remote") && !args.includes("--get-url"));
    const argv = args.map(arg => remote && arg === source.repository ? pathToFileURL(fixture.repo).href : arg);
    return actual.spawn(command, argv, {
      ...options,
      env: { ...options.env, ...fixture.env, GIT_CONFIG_GLOBAL: join(fixture.root, ".gitconfig") },
    });
  });
  return { ...fixture, calls, scratch, afterFetch };
}

it("does no work when cancelled before Git access or given embedded credentials", async () => {
  await expect(readGitPackage(source, AbortSignal.abort())).rejects.toThrow();
  await expect(readGitHead({ ...source, repository: "https://user:secret@example.org/pkg" }, signal))
    .rejects.toThrow(/^Invalid resource repository$/);
  expect(spawn).not.toHaveBeenCalled();
});

it("reads only declared bytes from one commit and rechecks the moving branch separately", async () => {
  const f = await setup();
  const raw = await readFile(join(f.repo, "multica/manifest.json"));
  const b = await f.publish("B");
  await f.git("update-ref", "refs/heads/main", f.commit);
  f.afterFetch.mockImplementationOnce(() => {
    execFileSync("git", ["update-ref", "refs/heads/main", b], { cwd: f.repo, env: f.env });
  });
  const a = await readGitPackage(source, signal);
  expect(await readGitHead(source, signal)).toBe(b);
  expect(a.git_commit).toBe(f.commit);
  expect(a.manifest).toBe(raw.toString("base64"));
  expect(a.files).toHaveLength(2);
  expect(a.files).toContainEqual({ path: script, mode: "100644", content: Buffer.from('module.exports = "A";\n').toString("base64") });
  expect(f.calls.some(args => args.includes("checkout"))).toBe(false);
  for (const dir of f.scratch) await expect(access(dir)).rejects.toThrow();
});

it("refuses a configured repository rewrite before any fetch", async () => {
  const f = await setup();
  await writeFile(join(f.root, ".gitconfig"), '[url "ssh://other.invalid/"]\n  insteadOf = ssh://git@fixture.invalid/\n');
  await expect(readGitPackage(source, signal)).rejects.toThrow(/rewrite/i);
  expect(f.calls.some(args => args.includes("fetch"))).toBe(false);
});

it("rejects links even if the linked file is tracked", async () => {
  const f = await setup();
  const target = join(f.repo, "multica", script);
  await unlink(target);
  await symlink("../SKILL.md", target);
  await f.git("commit", "-am", "link");
  await expect(readGitPackage(source, signal)).rejects.toThrow(/file|blob/i);
  for (const dir of f.scratch) await expect(access(dir)).rejects.toThrow();
});

it("does not use a remote failure as a public error message", async () => {
  await setup();
  await expect(readGitHead({ ...source, branch: "secret" }, signal)).rejects.toThrow(/^Git read failed. Check branch and repository access.$/);
});
