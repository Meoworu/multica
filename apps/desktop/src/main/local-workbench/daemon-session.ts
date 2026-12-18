import { z } from "zod";
import { localRequest } from "./request";

type Host = { apiURL: string; url: string };
const member = z.object({ id: z.string().uuid() });
const owner = member.extend({ email: z.literal("owner@local.invalid") });
const credential = member.extend({ token: z.string().min(1), workspace_id: z.string().uuid(), expires_at: z.string() });

export function sessionHeaders(host: Host, cookies: string[]) {
  const values = cookies.map(c => c.split(";")[0]);
  const csrf = values.find(c => c.startsWith("multica_csrf_session=")) ?? values.find(c => c.startsWith("multica_csrf="));
  if (!csrf) throw new Error("Local session expired");
  return { Cookie: values.join("; "), Origin: host.url, "X-CSRF-Token": csrf.slice(csrf.indexOf("=")+1), "Content-Type": "application/json" };
}

export async function revokeSession(host: Host, cookies: string[], id: string, request = localRequest) {
  const response = await request(host.apiURL + "/api/tokens/" + z.string().uuid().parse(id), {
    method: "DELETE", headers: sessionHeaders(host, cookies), timeout: 5000,
  });
  if (!response.ok && response.status !== 404) throw new Error("Token revocation failed");
}

export async function issueSession(
  host: Host, cookies: string[], workspaceId: string, request = localRequest,
  recordIssued?: (id: string) => Promise<void>,
) {
  const headers = sessionHeaders(host, cookies);
  const api = async (path: string, options: NonNullable<Parameters<typeof localRequest>[1]> = {}) => {
    const response = await request(host.apiURL + "/api/" + path, { headers, ...options });
    if (!response.ok) throw new Error(response.status === 401 || response.status === 403
      ? "Local session rejected" : "Local service unavailable");
    return response.json();
  };
  const user = owner.parse(await api("me"));
  if (!member.array().parse(await api("workspaces")).some(w => w.id === workspaceId)) throw new Error("Missing membership");
  const pat = credential.parse(await api("tokens", { method: "POST",
    body: JSON.stringify({ name: "Multica Local", workspace_id: workspaceId, scopes: ["full"], expires_in_days: 1 }) }));
  const revoke = (activeCookies = cookies) => revokeSession(host, activeCookies, pat.id, request);
  try {
    // Verification and immediate revocation can both lose connectivity.
    await recordIssued?.(pat.id);
    const expires = Date.parse(pat.expires_at);
    if (pat.workspace_id !== workspaceId || !(expires > Date.now())) throw new Error("Invalid token binding");
    const auth = { headers: { Authorization: "Bearer " + pat.token } };
    const check = async () => {
      const verified = owner.parse(await api("me", auth));
      const visible = member.array().parse(await api("daemon/workspaces", auth));
      if (verified.id !== user.id || visible.length !== 1 || visible[0].id !== workspaceId) throw new Error("Invalid daemon access");
    };
    let pending: Promise<void> | undefined;
    const verify = () => pending ??= check().finally(() => { pending = undefined; });
    await verify();
    return { verify, id: pat.id, token: pat.token, ownerId: user.id, workspaceId, expires, revoke };
  } catch (error) { await revoke(); throw error; }
}
