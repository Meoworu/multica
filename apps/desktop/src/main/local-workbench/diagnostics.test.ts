// @vitest-environment node
import { join } from "node:path";
import { expect, it } from "vitest";
import { scratch } from "./runtime-fixtures.test-helper";
import { Diagnostics } from "./diagnostics";

it("keeps a private allowlist across restarts and contains logging failures",async () => {
  const file = join(await scratch(),"events.json");
  const log = new Diagnostics(file);
  const event = {event:"start" as const, token:"secret",path:"/private"};
  await Promise.all([log.record(event),log.record({event:"exit",code:1})]);
  const rows = await new Diagnostics(file).read();
  expect(rows).toHaveLength(2);
  expect(Object.keys(rows[0])).toEqual(["time","event"]);
  await log.record({event:"directory", id:"secret"});
  expect(log.failed).toBe(true);
  expect(await log.read()).toEqual(rows);
});
