// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { createAuthStore } from "../auth/store";

afterEach(() => vi.unstubAllGlobals());
const user = {
  id: "550e8400-e29b-41d4-a716-446655440000",
  name: "Alice",
  email: "alice@example.com",
};

describe("LDAP authentication boundary", () => {
  it.each([
    {},
    { token: "t", user: {} },
    { token: 2, user },
    { token: "t", user: { ...user, id: "" } },
  ])("rejects malformed successful responses", async (body) => {
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValue(new Response(JSON.stringify(body), { status: 200 })),
    );
    await expect(
      new ApiClient("https://multica.test").ldapLogin("alice", "password"),
    ).rejects.toThrow("Invalid LDAP login response");
  });
  it.each([true, false])(
    "never persists the password (cookie mode %s)",
    async (cookieAuth) => {
      const fetchMock = vi
        .fn()
        .mockResolvedValue(
          new Response(JSON.stringify({ token: "t", user }), { status: 200 }),
        );
      vi.stubGlobal("fetch", fetchMock);
      const storage = {
        getItem: vi.fn(),
        setItem: vi.fn(),
        removeItem: vi.fn(),
      };
      const store = createAuthStore({
        api: new ApiClient("https://multica.test"),
        storage,
        cookieAuth,
      });
      await store.getState().loginWithLDAP("alice", "test-password");
      expect(store.getState().user?.id).toBe(user.id);
      expect(JSON.stringify(storage.setItem.mock.calls)).not.toContain(
        "test-password",
      );
      if (cookieAuth) expect(storage.setItem).not.toHaveBeenCalled();
      else expect(storage.setItem).toHaveBeenCalledWith("multica_token", "t");
    },
  );
  it("exits the session on a directory authorization failure", async () => {
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValue(
          new Response(
            JSON.stringify({
              error: "directory unavailable",
              code: "ldap_authorization_failed",
            }),
            { status: 503 },
          ),
        ),
    );
    const onUnauthorized = vi.fn();
    const client = new ApiClient("https://multica.test", { onUnauthorized });
    await expect(client.getMe()).rejects.toThrow();
    expect(onUnauthorized).toHaveBeenCalledOnce();
  });
});
