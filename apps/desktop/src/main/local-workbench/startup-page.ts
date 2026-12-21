import type { StartupStatus } from "../../shared/local-workbench";

export const startupURL = "data:text/html;charset=utf-8," + encodeURIComponent(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta http-equiv="Content-Security-Policy"
content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>Multica Local</title>
<style>
:root { color-scheme: light dark; font: 16px system-ui }
body { margin: 0; min-height: 100vh; display: grid; place-items: center }
main { width: min(440px, 85vw) }
h1 { font-size: 24px; letter-spacing: -.5px }
p { line-height: 1.55; min-height: 3.1em }
progress { width: 100% }
a { display: inline-block; margin-top: 16px; padding: 9px 18px; border-radius: 8px;
background: ButtonFace; color: ButtonText; border: 1px solid GrayText; text-decoration: none }
[hidden] { display: none }
</style><main><h1>Multica Local</h1>
<p role="status">Preparing local workspace</p><progress max="100"></progress><br>
<a id="cancel" href="multica-local:cancel">Cancel</a>
<a id="retry" hidden href="multica-local:retry">Start / Retry</a></main></html>`);

export function startupStatus(message: string): StartupStatus {
  const stage = /cancelled|paused|stopped/i.test(message) ? "stopped"
    : message === "Ready" ? "ready"
    : /image/i.test(message) ? "image"
    : /machine/i.test(message) ? "machine"
    : /services/i.test(message) ? "services"
    : /opening/i.test(message) ? "opening" : "checking";
  return { stage, message, actions: stage === "stopped" ? ["retry"] : stage === "ready" ? [] : ["cancel"] };
}

export function startupFailure(error: unknown): StartupStatus {
  const detail = error instanceof Error ? error.message : "";
  const reason = /ENOSPC|^Free disk space/i.test(detail) ? "space"
    : /reinstall|runtime package|runtime.json|release.json/i.test(detail) ? "package"
    : /ownership|owner.json/i.test(detail) ? "ownership"
    : /timeout|timed out/i.test(detail) ? "timeout" : "startup";
  const timeout = /local machine status timed out/i.test(detail) ? "Local machine status did not settle. Retry startup."
    : /local machine socket timed out/i.test(detail) ? "Docker socket is unavailable. Retry startup."
    : /local machine Docker engine timed out/i.test(detail) ? "Docker did not respond in time. Retry startup."
    : /machine/i.test(detail) ? "Local machine timed out. Retry startup." : "Local services timed out. Retry startup.";
  const messages = {
    space: "Free up space for the local image and retry.",
    package: "The local package is missing or damaged. Reinstall the complete Multica Local package.",
    ownership: "Cannot confirm ownership. Check the original installation before retrying.",
    timeout,
    startup: /^Docker access denied/.test(detail) ? "Docker access denied. Check local permissions."
      : /^Docker engine check failed/.test(detail) ? "Docker engine check failed. Check the local runtime installation."
      : "Startup incomplete. Check permissions, virtualization and free space, then retry.",
  };
  return { stage: "failed", reason, message: messages[reason], actions: ["retry"] };
}

export function renderStatus(status: StartupStatus) {
  const percent = status.message.match(/(\d+)%$/)?.[1];
  return `if (location.href === ${JSON.stringify(startupURL)}) {
    document.querySelector("p").textContent = ${JSON.stringify(status.message)};
    document.querySelector("#cancel").hidden = ${!status.actions.includes("cancel") && !status.actions.includes("retry-stop")};
    document.querySelector("#cancel").textContent = ${JSON.stringify(status.actions.includes("retry-stop") ? "Retry Stop" : "Cancel")};
    document.querySelector("#retry").hidden = ${!status.actions.includes("retry")};
    const bar = document.querySelector("progress");
    bar.hidden = ${!status.actions.includes("cancel")};
    ${percent ? "bar.value = " + Number(percent) : 'bar.removeAttribute("value")'};
  }`;
}
