import { execFile } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { promisify } from "node:util";
import { vi } from "vitest";
import { scratch } from "./runtime-fixtures.test-helper";

const run = promisify(execFile);

export async function resourceFixture() {
  const root = await scratch();
  const repo = join(root, "fixture repo");
  const env = {
    PATH: process.env.PATH,
    HOME: root,
    GIT_CONFIG_NOSYSTEM: "1",
    GIT_CONFIG_GLOBAL: "/dev/null",
    GIT_TERMINAL_PROMPT: "0",
    GIT_ALLOW_PROTOCOL: "file",
  };
  await mkdir(repo);
  const git = vi.fn(async (...args: string[]) => {
    const { stdout } = await run("git", ["-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", ...args], { cwd: repo, env });
    return stdout;
  });
  await git("init", "--template=", "-b", "main");

  async function publish(version: string) {
    const dir = join(repo, "multica", "skills", "fixture");
    await mkdir(join(dir, "scripts"), { recursive: true });
    const files: Record<string, string> = {};
    for (const [path, body] of [
      ["SKILL.md", "---\nname: fixture\ndescription: Test resource\n---\nRead the fixture."],
      ["scripts/read.cjs", "module.exports = " + JSON.stringify(version) + ";\n"],
    ] as const) {
      await writeFile(join(dir, path), body);
      files["skills/fixture/" + path] = createHash("sha256").update(body).digest("hex");
    }
    await writeFile(join(repo, "multica", "manifest.json"), JSON.stringify({
      schemaVersion: 1, qspecVersion: "1", flashVersion: "1", script: "sh", files,
    }));
    await git("add", "multica");
    await git("commit", "-m", version);
    return (await git("rev-parse", "HEAD")).trim();
  }

  const commit = await publish("A");
  git.mockClear();
  const session = {
    workspaceId: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    ownerId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    cookies: ["multica_csrf=fixture"],
  };
  const request = vi.fn(async (_url: string) => Response.json({}));
  const now = vi.fn(() => Date.UTC(2026, 0, 1));
  return { root, repo, env, git, publish, commit, session, request, now };
}
