// @vitest-environment node
import { join } from "node:path";
import { readFile, writeFile } from "node:fs/promises";
import { expect, it, vi } from "vitest";
import { scratch } from "./runtime-fixtures.test-helper";
import { localProfile } from "./daemon-profile";
import { DaemonSupervisor, verifyPreviousShutdown, canRetryLocalIssue } from "./daemon-supervisor";
import type { LocalManager } from "./manager";

const revoke = vi.hoisted(() => vi.fn(async () => {}));
const retryRevoke = vi.hoisted(() => vi.fn(async () => {}));
vi.mock("./daemon-session", () => ({
  revokeSession: retryRevoke,
  issueSession: async (_host: unknown, _cookies: unknown, _workspace: unknown, _request: unknown,
    recordIssued: (id: string) => Promise<void>) => {
    await recordIssued("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa");
    return {
    id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", token: "fixture", ownerId: "owner", expires: Date.now()+86400000,
    revoke, verify: async () => {},
    };
  },
}));

it.each(["wait","cancel","return","offline","recover"] as const)("honors %s with an in-flight task", async choice => {
  const base = await scratch();
  const id = "b".repeat(16);
  const cli = join(base,"test-cli");
  const profile = await localProfile(base,id);
  const marker = join(profile.dir,"daemon.shutdown.json");
  const fixture = `#!${process.execPath}
const fs = require("node:fs");
if (process.argv.includes("probe-runtimes")) {
  console.log(JSON.stringify({provider_summary:{codex:1}}));
  process.exit(0);
}
const socket = new (require("node:net").Socket)({fd:3,readable:true,writable:true});
let active = 1;
require("node:readline").createInterface({input:socket}).on("line", line => {
  if(JSON.parse(line).action === "status") active = 0;
  socket.write(JSON.stringify({generation:1,connected:true,paused:true,claims:0,active,tasks:active?{task:"running"}:{}})+"\\n");
});
process.on("SIGTERM",() => {
  fs.writeFileSync("daemon.shutdown.json",JSON.stringify({pid:process.pid,cleanup_confirmed:true,active}));
  process.exit(0);
});`;
  await writeFile(cli,fixture,{mode:0o700});
  const decide = vi.fn().mockResolvedValueOnce(choice === "offline" ? "cancel" : choice).mockResolvedValue("cancel");
  const daemon = new DaemonSupervisor(base,id,cli,decide);
  const host = {apiURL:"http://127.0.0.1:8080",state:"ready",instance:{id:"local"},note:vi.fn()} as unknown as LocalManager;
  await daemon.connect(host,[],"ws");
  if (choice === "recover") {
    const first = daemon["process"]!;
    await first.command("status");
    first.child.kill("SIGTERM");
    await first.done;
    clearTimeout(daemon["timer"]);
    try {
      for (let i=0;i<3;i++) await daemon["observe"](daemon["intent"]);
      expect(daemon.status.attempts).toBe(1);
      expect(daemon["process"]?.child.pid).not.toBe(first.child.pid);
      await daemon["process"]!.command("status");
    } finally { await daemon.stop(); }
    return;
  }
  if (choice === "offline") {
    revoke.mockRejectedValueOnce(new Error("401")).mockRejectedValueOnce(new Error("unreachable"));
    await expect(daemon.stop()).rejects.toThrow("401");
    expect(await daemon.stop(true)).toBe(true);
    expect(host.note).toHaveBeenCalledOnce();
    const restarted = new DaemonSupervisor(base,id,cli,decide);
    await restarted.connect(host,[],"ws");
    expect(retryRevoke).toHaveBeenCalledWith(host, [], "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa");
    await restarted.stop();
    return;
  }
  expect(await daemon.stop()).toBe(choice !== "return");
  expect(decide).toHaveBeenCalledWith({task:"running"});
  if (choice === "return") {
    await expect(readFile(marker)).rejects.toMatchObject({code:"ENOENT"});
    expect(await daemon.stop()).toBe(true);
  }
  expect(JSON.parse(await readFile(marker,"utf8")).active).toBe(choice === "wait" ? 0 : 1);
  await expect(readFile(join(profile.dir,"config.json"))).rejects.toMatchObject({code:"ENOENT"});
});

it("blocks maintenance for unknown or unconfirmed prior processes", async () => {
  const base = await scratch();
  const id = "c".repeat(16);
  const profile = await localProfile(base,id);
  const daemon = new DaemonSupervisor(base,id,"/missing",async () => "return");
  await writeFile(join(profile.dir,"daemon.shutdown.json"),JSON.stringify({pid:1,cleanup_confirmed:false}));
  await expect(daemon.stop()).rejects.toThrow("not confirmed");
  await writeFile(join(profile.dir,"daemon.shutdown.json"),JSON.stringify({pid:1,cleanup_confirmed:true}));
  await writeFile(join(profile.dir,"daemon.pid"),"2");
  await expect(daemon.stop()).rejects.toThrow("not confirmed");
});

it("keeps only the intended binding after launch failure", async () => {
  const base = await scratch();
  const cli = join(base, "probe");
  const daemon = new DaemonSupervisor(base, "a".repeat(16), cli, async () => "return");
  const host = { instance: { id: "local" } } as LocalManager;
  await writeFile(cli, '#!/bin/sh\necho \'{"provider_summary":{}}\'\n', {mode:0o700});
  await daemon.connect(host, [], "A");
  await writeFile(cli, "#!/bin/sh\nexit 1\n");
  await expect(daemon.connect(host, [], "B")).rejects.toThrow();
  expect(daemon.status.workspaceId).toBe("B");
  await expect(daemon.rescan("A")).rejects.toThrow("Workspace changed");
  await writeFile(cli, '#!/bin/sh\necho \'{"provider_summary":{}}\'\n');
  await daemon.connect(host, [], "A");
  expect(daemon.status.workspaceId).toBe("A");
  await daemon.stop();
});

it("requires a different verified boot and matching PID before retiring an interrupted process", async () => {
  const dir = await scratch();
  const boot = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
  const next = async () => "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
  const marker = join(dir, "daemon.shutdown.json");
  const pid = join(dir, "daemon.pid");
  await writeFile(marker, JSON.stringify({pid:42, cleanup_confirmed:false, boot_session:boot}));
  await writeFile(pid, "41");
  await expect(verifyPreviousShutdown(dir, next)).rejects.toThrow("not confirmed");
  await writeFile(pid, "42");
  await expect(verifyPreviousShutdown(dir, async () => boot)).rejects.toThrow("not confirmed");
  await verifyPreviousShutdown(dir, next);
  await verifyPreviousShutdown(dir, next);
  await expect(readFile(pid)).rejects.toMatchObject({code:"ENOENT"});
  expect(JSON.parse(await readFile(marker,"utf8")).cleanup_confirmed).toBe(true);
});

it("offers rerun only for a failed issue on the recorded dispatch", () => {
  const record = { Runtime: "machine", Dispatch: "generation" };
  const failed = { runtime_id: "machine", dispatched_at: "generation", status: "failed" };
  expect(canRetryLocalIssue(record, failed)).toBe(false);
  const issue = { ...failed, issue_linked: true };
  expect(canRetryLocalIssue(record, issue)).toBe(true);
  expect(canRetryLocalIssue(record, { ...issue, dispatched_at: "later" })).toBe(false);
  expect(canRetryLocalIssue(record, { ...issue, runtime_id: "other" })).toBe(false);
});

it("measures verification calls across ten idle minutes", async () => {
  const request = await import("./request");
  const base = await scratch();
  const id = "e".repeat(16);
  const cli = join(base,"fixture");
  const profile = await localProfile(base,id);
  await writeFile(cli,`#!${process.execPath}
const fs = require("node:fs");
if (process.argv.includes("probe-runtimes")) {
  console.log(JSON.stringify({provider_summary:{codex:1}}));
  process.exit(0);
}
const socket = new (require("node:net").Socket)({fd:3,readable:true,writable:true});
let paused = true;
require("node:readline").createInterface({input:socket}).on("line", line => {
  const {action} = JSON.parse(line);
  if(action==="resume") paused=false;
  socket.write(JSON.stringify({generation:1,connected:true,healthy:true,paused,claims:0,active:0,tasks:{}})+"\\n");
});
process.on("SIGTERM",() => {
  fs.writeFileSync("daemon.shutdown.json",JSON.stringify({pid:process.pid,cleanup_confirmed:true}));
  process.exit(0);
});`,{mode:0o700});
  const daemon = new DaemonSupervisor(base,id,cli,async () => "cancel");
  const host = {state:"ready",instance:{id:"local"}} as LocalManager;
  vi.useFakeTimers({toFake:["setTimeout","clearTimeout","Date"]});
  try {
    await daemon.connect(host,[],"ws");
    const pid = daemon["process"]!.child.pid;
    await writeFile(join(profile.dir,"daemon.port"),JSON.stringify({pid,port:12345}));
    vi.spyOn(request,"localRequest").mockResolvedValue({json:async()=>({pid,profile:profile.name,daemon_id:profile.daemonId,status:"running",agents:["codex"]})} as Awaited<ReturnType<typeof request.localRequest>>);
    const verify = vi.spyOn(daemon["session"]!,"verify");
    for(let i=0;i<200;i++){
      await vi.advanceTimersByTimeAsync(i===0?1500:3000);
      await daemon["serial"];
      expect(daemon.status.state).toBe("running");
    }
    expect(verify).toHaveBeenCalledTimes(1);
  } finally {
    vi.useRealTimers();
    vi.restoreAllMocks();
    await daemon.stop();
  }
});

it("recovers a failed launch after three misses and stops the observation loop on request", async () => {
  const base = await scratch();
  const cli = join(base, "probe");
  const daemon = new DaemonSupervisor(base,"a".repeat(16),cli, async () => "return");
  const host = {instance:{id:"local"}} as LocalManager;
  await writeFile(cli,"#!/bin/sh\nexit 1\n",{mode:0o700});
  vi.useFakeTimers({toFake:["setTimeout","clearTimeout","Date"]});
  try {
    await expect(daemon.connect(host,[],"ws")).rejects.toThrow();
    for (const delay of [1500,3000,3000]) {
      await vi.advanceTimersByTimeAsync(delay);
      await daemon["serial"];
    }
    expect(daemon.status.attempts).toBe(1);
    expect(daemon.status.nextAttemptAt).toBe(Date.now()+15000);
    await daemon.stop();
    await vi.advanceTimersByTimeAsync(600000);
    expect(daemon.status.state).toBe("stopped");
  } finally { vi.useRealTimers(); }
});

it("keeps recovery paused if cleanup becomes uncertain before relaunch", async () => {
  const base = await scratch();
  const id = "b".repeat(16);
  const profile = await localProfile(base, id);
  const daemon = new DaemonSupervisor(base, id, join(base, "missing-cli"), async () => "return");
  const marker = join(profile.dir, "daemon.shutdown.json");
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  try {
    await expect(daemon.connect({ instance: { id: "local" } } as LocalManager, [], "ws")).rejects.toThrow();
    const close = daemon["closeCurrent"].bind(daemon);
    daemon["closeCurrent"] = async (...args) => {
      const stopped = await close(...args);
      await writeFile(marker, JSON.stringify({ pid: 42, cleanup_confirmed: false }));
      return stopped;
    };
    for (const delay of [1500, 3000, 3000, 600000]) {
      await vi.advanceTimersByTimeAsync(delay);
      await daemon["serial"];
    }
    expect(daemon.status).toMatchObject({ state: "recovery_paused", reason: "cleanup", attempts: 1 });
  } finally {
    vi.useRealTimers();
    await daemon.diagnostics?.flush();
  }
});
