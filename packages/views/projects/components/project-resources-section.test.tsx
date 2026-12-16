import { expect, it, vi } from "vitest";
import { confirmLocalDirectory, revokeLocalDirectory } from "../../platform/local-directory";

it("confirms only the selected binding and releases the specified resource", async () => {
  const confirm = vi.fn().mockResolvedValue(true);
  const revoke = vi.fn();
  vi.stubGlobal("desktopAPI", { confirmLocalDirectory: confirm, revokeLocalDirectory: revoke });
  try {
    expect(await confirmLocalDirectory("project","/fixture","in_place")).toBe(true);
    await revokeLocalDirectory("resource");
    expect(confirm).toHaveBeenCalledWith("project","/fixture","in_place");
    expect(revoke).toHaveBeenCalledWith("resource");
  } finally { vi.unstubAllGlobals(); }
});
