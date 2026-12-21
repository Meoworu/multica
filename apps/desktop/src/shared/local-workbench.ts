export type StartupStage = "checking" | "image" | "machine" | "services" | "opening" | "ready" | "stopped" | "failed";
export interface StartupStatus {
  stage: StartupStage;
  message: string;
  reason?: "space" | "package" | "ownership" | "timeout" | "startup";
  actions: ("retry" | "cancel" | "retry-stop")[];
}
export type LocalCapability =
  | { state: "unavailable" | "no-tools" | "paused"; canClaim: false }
  | { state: "online"; canClaim: true; generation: number };
