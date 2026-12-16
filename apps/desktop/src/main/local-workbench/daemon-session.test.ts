// @vitest-environment node
import { expect, it, vi } from "vitest";
import { offlineFixture } from "./runtime-fixtures.test-helper";
import { localProfile } from "./daemon-profile";
import { issueSession } from "./daemon-session";
import { trusted } from "./local-ipc";

const ws = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
it("reuses the installation profile without inheriting cloud credentials", async () => {
  const { root } = await offlineFixture();
  const first = await localProfile(root, "1".repeat(16));
  const next = await localProfile(root, "1".repeat(16));
  expect(first.daemonId).toBe(next.daemonId);
  expect(first.dir.startsWith(root)).toBe(true);
  expect(first.env.MULTICA_TOKEN).toBeUndefined();
  await expect(localProfile(root, "2".repeat(16))).rejects.toThrow();
});
it("restricts IPC to the active top-level loopback frame", () => {
  const origin = "http://127.0.0.1:8000";
  expect(trusted(origin, origin + "/ws", true, 1, 1)).toBe(true);
  for (const url of ["https://example.org", "data:text/html,test", origin+"1", origin.replace("127.0.0.1","localhost")])
    expect(trusted(origin, url, true, 1, 1)).toBe(false);
  expect(trusted(origin, origin, false, 1, 1)).toBe(false);
  expect(trusted(origin, origin, true, 2, 1)).toBe(false);
});
it.each(["owner", "workspace", "expanded", "expired", "ok"])("checks session binding %s", async mode => {
  const request = vi.fn(async (url: string) => {
    if(url.endsWith("/me")) return Response.json({ id, email: mode==="owner" ? "other" : "owner@local.invalid" });
    if(url.endsWith("/api/workspaces")) return Response.json([{id:mode==="workspace"?id:ws}]);
    if(url.endsWith("/tokens")) return Response.json({id,token:"fixture",workspace_id:ws,expires_at:new Date(Date.now()+(mode==="expired"?-1:86400000)).toISOString()});
    return Response.json(mode==="expanded"?[{id:ws},{id}]:[{id:ws}]);
  });
  const result = issueSession({apiURL:"http://127.0.0.1:8000",url:"http://127.0.0.1:8001"},["multica_csrf=fixture"],ws,request);
  if(mode==="ok") expect((await result).ownerId).toBe(id);
  else await expect(result).rejects.toThrow();
});

it("records only the issued token ID before verification and revocation lose connectivity", async () => {
  const recorded = vi.fn(async (_id: string) => {});
  let issued = false;
  const request = async (url: string) => {
    if (issued) throw new Error("offline");
    if (url.endsWith("/me")) return Response.json({ id, email: "owner@local.invalid" });
    if (url.endsWith("/workspaces")) return Response.json([{ id: ws }]);
    issued = true;
    return Response.json({ id, token: "fixture", workspace_id: ws, expires_at: new Date(Date.now()+60000).toISOString() });
  };
  await expect(issueSession({apiURL:"http://127.0.0.1:8000",url:"http://127.0.0.1:8001"},
    ["multica_csrf=fixture"],ws,request,recorded)).rejects.toThrow("offline");
  expect(recorded.mock.calls).toEqual([[id]]);
});
