"use client";

import { ChooseRuntimePage } from "@multica/views/agents/choose-runtime-page";
import { useLocalDaemonStatus } from "@multica/views/platform";

export default function NewAgentRoute() {
  const local = useLocalDaemonStatus();
  return <ChooseRuntimePage hasLocalMachine={!!local.rescan}
    localDaemonId={local.daemonId} localMachineName={local.deviceName}
    bootstrapping={local.state === "starting"} localTools={local.tools}
    localUpgradeTarget={local.upgradeTarget}
    localError={local.state === "disconnected"}
    onRescan={local.rescan} />;
}
