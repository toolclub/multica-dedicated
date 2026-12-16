// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { RuntimeConfig } from "../../../shared/runtime-config";
import { deploymentDownloadPageUrl } from "./download-page";

function configWithAppUrl(appUrl: string): RuntimeConfig {
  return {
    schemaVersion: 1,
    apiUrl: appUrl,
    wsUrl: `${appUrl.replace(/^http/, "ws")}/ws`,
    appUrl,
  };
}

describe("deploymentDownloadPageUrl", () => {
  it("derives /download from the configured app origin", () => {
    expect(
      deploymentDownloadPageUrl({
        ok: true,
        config: configWithAppUrl("https://multica.example.invalid"),
      }),
    ).toBe("https://multica.example.invalid/download");
  });

  it("collapses trailing slashes on the origin", () => {
    expect(
      deploymentDownloadPageUrl({
        ok: true,
        config: configWithAppUrl("http://10.0.0.25:28198/"),
      }),
    ).toBe("http://10.0.0.25:28198/download");
  });

  it("returns null when the runtime config failed", () => {
    expect(
      deploymentDownloadPageUrl({
        ok: false,
        error: { message: "broken" },
      }),
    ).toBeNull();
  });
});
