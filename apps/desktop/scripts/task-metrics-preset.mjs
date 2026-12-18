import { readFile, writeFile, rm } from "node:fs/promises";
import { join } from "node:path";

export async function bundleMetrics(dir, file) {
  const target = join(dir, "task-metrics.json");
  if (!file) return rm(target, { force: true });
  const env = Object.fromEntries(
    (await readFile(file, "utf8")).split(/\r?\n/).flatMap((line) => {
      const pair = line.match(/^([A-Z_]+)=(.*)$/);
      return pair
        ? [[pair[1], pair[2].trim().replace(/^(['"])(.*)\1$/, "$2")]]
        : [];
    }),
  );
  const base = new URL(env.QDIFY_API_BASE);
  const link = new URL(env.FEISHU_BITABLE_URL);
  const app = link.pathname.split("/").filter(Boolean).at(-1);
  const table = link.searchParams.get("table");
  if (
    [base, link].some(
      (url) =>
        url.protocol !== "https:" || url.username || url.password || url.hash,
    ) ||
    !/(^|\.)feishu\.cn$/.test(link.hostname) ||
    !/^tbl[a-zA-Z0-9_-]+$/.test(table ?? "") ||
    !/^[a-zA-Z0-9_-]+$/.test(app ?? "") ||
    (env.FEISHU_VIEW_ID &&
      link.searchParams.has("view") &&
      env.FEISHU_VIEW_ID !== link.searchParams.get("view")) ||
    base.search ||
    !/^\/v1(?:\/workflows\/run)?\/?$/.test(base.pathname) ||
    !env.QDIFY_API_KEY ||
    !app ||
    !table ||
    env.FEISHU_APP_TOKEN !== app ||
    env.FEISHU_TABLE_ID !== table
  )
    throw Error("Invalid metrics preset");
  if (env.FEISHU_VIEW_ID) link.searchParams.set("view", env.FEISHU_VIEW_ID);
  const preset = {
    pmoBase: process.env.MULTICA_TEAM_PMO_BASE,
    url: base.origin + "/v1/workflows/run",
    link: link.href,
    key: env.QDIFY_API_KEY,
  };
  await writeFile(target, JSON.stringify(preset), { mode: 0o600 });
}
