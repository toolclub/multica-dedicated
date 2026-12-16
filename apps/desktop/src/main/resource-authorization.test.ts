// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ResourceAuthorization } from "./resource-authorization";

describe("native LDAP resource authorization", () => {
  it("uses the observed API credential only for resources on the configured origin", () => {
    const auth = new ResourceAuthorization("https://company.test");
    auth.headers("https://company.test/api/me", { Authorization: "Bearer test-jwt" });
    expect(auth.headers("https://company.test/api/attachments/a/signed-download?signature=s", {})).toEqual({ Authorization: "Bearer test-jwt" });
    expect(auth.headers("https://company.test/uploads/avatar.png", {})).toEqual({ Authorization: "Bearer test-jwt" });
    expect(auth.headers("https://elsewhere.test/uploads/avatar.png", {})).toEqual({});
    expect(auth.headers("https://elsewhere.test/uploads/avatar.png", { Authorization: "Bearer test-jwt" })).toEqual({});
    expect(auth.headers("https://company.test.evil.test/uploads/a", {})).toEqual({});
    expect(auth.headers("https://company.test/unrelated", {})).toEqual({});
  });
  it("does not learn credentials from other origins or overwrite explicit credentials", () => {
    const auth = new ResourceAuthorization("https://company.test");
    auth.headers("https://elsewhere.test/api/me", { Authorization: "Bearer foreign" });
    expect(auth.headers("https://company.test/uploads/a", {})).toEqual({});
    auth.headers("https://company.test/api/me", { authorization: "Bearer current" });
    expect(auth.headers("https://company.test/uploads/a", { Authorization: "Bearer explicit" })).toEqual({ Authorization: "Bearer explicit" });
  });
  it("drops credentials before a new login or on logout", () => {
    const auth = new ResourceAuthorization("http://company.test:28198");
    for (const boundary of ["/auth/logout", "/auth/ldap"]) {
      auth.headers("http://company.test:28198/api/me", { Authorization: "Bearer old" });
      auth.headers("http://company.test:28198" + boundary, { Authorization: "Bearer old" });
      expect(auth.headers("http://company.test:28198/uploads/a", {})).toEqual({});
    }
  });
});
