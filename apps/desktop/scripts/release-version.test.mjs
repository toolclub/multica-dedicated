// @vitest-environment node
import { describe, expect, it } from "vitest";
import { managedReleaseVersion, buildTimestamp } from "./release-version.mjs";
describe("managed release identity", () => {
  it("keeps the Multica source version and dated build number", () => {
    expect(managedReleaseVersion({ MULTICA_RELEASE_VERSION: "0.4.37-ldap.20260908.1" })).toBe("0.4.37-ldap.20260908.1");
    expect(managedReleaseVersion({})).toBeNull();
  });
  it.each(["", "0.2.0-ldap.20260908.01", "0.4.37-ldap.20260230.1", "0.4.37-ldap.20261308.1", "1.2.3", "1.2.3-ldap.20260908.0", "1.2.3;echo bad"])("rejects invalid release %s", (v) => {
    expect(() => managedReleaseVersion({ MULTICA_RELEASE_VERSION: v })).toThrow();
  });
  it("uses a shared UTC timestamp for all target builds", () => {
    expect(buildTimestamp({ MULTICA_BUILD_TIME: "2026-09-08T06:30:00Z" })).toBe("2026-09-08T06:30:00Z");
    expect(() => buildTimestamp({ MULTICA_BUILD_TIME: "today" })).toThrow();
  });
});
