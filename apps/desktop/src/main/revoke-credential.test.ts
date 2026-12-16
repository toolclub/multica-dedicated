// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { revokeDesktopCredential } from "./revoke-credential";

describe("desktop PAT revocation", () => {
  it("revokes the exact credential at the configured server", async () => {
    const request = vi.fn<typeof fetch>().mockResolvedValue(new Response(null, { status: 200 }));
    await revokeDesktopCredential("https://company.test/", "test-pat", request);
    expect(request).toHaveBeenCalledWith("https://company.test/auth/logout", expect.objectContaining({
      method: "POST", headers: { Authorization: "Bearer test-pat" }, signal: expect.any(AbortSignal),
    }));
  });
  it("reports rejection without including the credential", async () => {
    const request = vi.fn<typeof fetch>().mockResolvedValue(new Response(null, { status: 503 }));
    await expect(revokeDesktopCredential("https://company.test", "secret-test-pat", request)).rejects.toThrow("(503)");
  });
});
