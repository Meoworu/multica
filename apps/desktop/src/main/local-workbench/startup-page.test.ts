// @vitest-environment node
import { expect, it } from "vitest";
import { startupFailure, startupStatus, startupURL } from "./startup-page";

it("keeps startup actions local and removes private error details", () => {
  expect(decodeURIComponent(startupURL)).toContain("default-src 'none'");
  expect(startupStatus("Copying local image 42 of 420 bytes · 10%").actions).toEqual(["cancel"]);
  expect(startupStatus("Import cancelled").actions).toEqual(["retry"]);
  for (const [detail, reason] of [
    ["Free disk space", "space"], ["Invalid runtime package", "package"],
    ["ownership changed", "ownership"], ["Services timed out", "timeout"], ["failed", "startup"],
  ]) {
    const status = startupFailure(new Error(detail + " /private/test token=example"));
    expect(status).toMatchObject({ stage: "failed", reason, actions: ["retry"] });
    expect(status.message).not.toContain("example");
  }
});

it("distinguishes readiness timeouts without exposing command output", () => {
  for (const [stage, hint] of [["status", "status"], ["socket", "socket"], ["Docker engine", "Docker"]]) {
    const failure = startupFailure(new Error("local machine " + stage + " timed out. token=secret"));
    expect(failure.reason).toBe("timeout");
    expect(failure.message).toContain(hint);
    expect(failure.message).not.toContain("secret");
  }
});
