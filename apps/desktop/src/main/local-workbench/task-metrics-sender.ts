import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { homedir } from "node:os";
import { z } from "zod";
import {
  WriteRejected,
  claimSchema,
  gateway,
  matches,
  type Claim,
} from "./task-metrics-gateway";

export type LocalAPI = (
  op: string,
  body?: Record<string, unknown>,
) => Promise<unknown>;
export async function developer() {
  try {
    return (
      await promisify(execFile)(
        "git",
        ["config", "--global", "--get", "user.name"],
        {
          cwd: homedir(),
          timeout: 3000,
          env: {
            HOME: homedir(),
            PATH: process.env.PATH,
            XDG_CONFIG_HOME: process.env.XDG_CONFIG_HOME,
          },
        },
      )
    ).stdout.trim();
  } catch {
    return "";
  }
}

export async function deliver(
  c: Claim,
  remote: ReturnType<typeof gateway>,
  api: LocalAPI,
  active: () => Promise<boolean>,
) {
  const { snapshot, verify, ...meta } = c;
  let uncertain = verify;
  try {
    if (!(await active())) return;
    let rows = await remote.find(c.issue);
    if (!rows.length && !verify) {
      if (!(await active())) return;
      await api("intent", meta);
      if (!(await active())) return;
      // Final per-issue authorization durably arms this lease exactly once.
      z.object({ ok: z.literal(true) }).parse(await api("dispatch", meta));
      uncertain = true;
      await remote.add(c);
      rows = await remote.find(c.issue);
    }
    const ok = rows.length === 1 && matches(rows[0], c);
    await api("receipt", {
      ...meta,
      result: ok ? "sent" : "held",
      record: ok ? rows[0].id : "",
    });
  } catch (error) {
    await api("receipt", {
      ...meta,
      result:
        error instanceof WriteRejected
          ? "rejected"
          : uncertain
            ? "verify"
            : "retry",
    }).catch(() => undefined);
  }
}

export async function drain(
  api: LocalAPI,
  remote: ReturnType<typeof gateway>,
  active: () => Promise<boolean>,
) {
  const name = await developer();
  while (await active()) {
    const batch = z
      .array(claimSchema)
      .max(20)
      .parse(await api("claim", { developer: name }));
    if (!batch.length) return;
    const worker = async () => {
      while (batch.length) {
        const item = batch.shift();
        if (item) await deliver(item, remote, api, active);
      }
    };
    await Promise.all(Array.from({ length: 4 }, worker));
  }
}
