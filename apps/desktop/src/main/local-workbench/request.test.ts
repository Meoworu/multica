// @vitest-environment node
import { createServer } from "node:http";
import { once } from "node:events";
import { expect, it } from "vitest";
import { localRequest } from "./request";

it("delivers the subscription revision in a DELETE body over loopback", async () => {
  const server = createServer(async (req, res) => {
    const chunks: Buffer[] = [];
    for await (const chunk of req) chunks.push(chunk);
    res.end(Buffer.concat(chunks));
  });
  server.listen(0, "127.0.0.1");
  try {
    await once(server, "listening");
    const address = server.address();
    if (!address || typeof address === "string") throw new Error("Missing test listener");
    const body = JSON.stringify({ revision: 2 });
    const result = await localRequest(`http://127.0.0.1:${address.port}/subscription`, { method: "DELETE", body });
    expect(result.status).toBe(200);
    expect(await result.text()).toBe(body);
  } finally {
    server.close();
  }
});
