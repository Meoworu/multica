// Keep navigation aligned with normalizeMaterialSource in material_decision.go.
export function materialURL(raw: string, kind: "ui" | "prd" | "tech-doc") {
  if (!URL.canParse(raw) || /[\s\\]/.test(raw)) return;
  const url = new URL(raw);
  if (url.protocol !== "https:" || url.username || url.password || url.port)
    return;
  if (kind !== "ui") {
    return /(^|\.)feishu\.cn$/.test(url.hostname) && url.pathname !== "/"
      ? raw
      : undefined;
  }
  const params = url.searchParams;
  if (
    raw.startsWith(
      "https://zhuque.corp.qunar.com/jarvis/control/figma/check?",
    ) &&
    !raw.includes("#") &&
    params.size === 2 &&
    /^(FD|PT|TRAIN)-\d{1,32}$/.test(params.get("pmo") ?? "") &&
    /^[a-zA-Z0-9_-]+$/.test(params.get("figmaKey") ?? "")
  )
    return raw;
  return undefined;
}
