import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { homedir } from "node:os";
import { z } from "zod";
import {
  WriteRejected,
  claimSchema,
  gateway,
  matches,
  traceOnly,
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
  const { issue, lease, revision, digest } = c;
  const meta = { issue, lease, revision, digest };
  async function receipt(result: "sent" | "retry", reason = "", record = "") {
    try {
      z.object({ ok: z.literal(true) }).parse(
        await api("receipt", { ...meta, result, reason, record }),
      );
      return result;
    } catch {
      // Only a persisted success can resolve a lost local receipt response.
      if (result === "sent") {
        const current = z
          .object({ status: z.string(), revision: z.number().int() })
          .safeParse(await api("outcome?issue=" + issue).catch(() => null));
        if (
          current.success &&
          current.data.status === "sent" &&
          current.data.revision === revision
        )
          return "sent" as const;
      }
      return "retry" as const;
    }
  }
  if (!(await active())) return "skipped" as const;
  if (!traceOnly(c) && (typeof c.snapshot.PMO !== "string" || !c.snapshot.PMO.trim()))
    return receipt("retry", "missing_pmo");
  const rows = await remote.find(issue, c).catch(() => c.workflow_version === "general-v1" ? null : []);
  if (!rows) return c.verify ? "skipped" as const : receipt("retry", "lookup_failed");
  if (!(await active())) return "skipped" as const;
  const match = rows.find((row) => matches(row, c));
  if (match) return receipt("sent", "", match.id);
  if (c.verify) return "skipped" as const;
  const ok = z.object({ ok: z.literal(true) });
  try {
    ok.parse(await api("intent", meta));
    if (!(await active())) return "skipped" as const;
    ok.parse(await api("dispatch", meta));
  } catch {
    return "skipped" as const;
  }
  try {
    let record: string;
    try {
      if (!(await active())) return "skipped" as const;
      record = await remote.add(c);
    } catch (error) {
      if (
        !(error instanceof WriteRejected) ||
        error.message !== "optional_column" ||
        c.writeMode === "minimal"
      )
        throw error;
      if (!(await active())) return receipt("retry", "optional_column");
      ok.parse(await api("validate", meta));
      if (!(await active())) return "skipped" as const;
      record = await remote.add(c, true);
    }
    return receipt("sent", "", record);
  } catch (error) {
    return receipt(
      "retry",
      error instanceof WriteRejected ? error.message : "unknown_write",
    );
  }
}

export async function drain(
  api: LocalAPI,
  remote: ReturnType<typeof gateway>,
  active: () => Promise<boolean>,
  canClaim: () => boolean = () => true,
) {
  const name = await developer();
  while (canClaim() && (await active())) {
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
