// @vitest-environment node
import { describe, expect, it } from "vitest";
import { configFromServerAddress, DEFAULT_SERVER_ADDRESS, serverAddressFromConfig } from "./server-address";

describe("server address", () => {
  it.each([
    ["192.168.1.20:28198", false, "http://192.168.1.20:28198", "ws://192.168.1.20:28198/ws"],
    [" api.example.com:443 ", true, "https://api.example.com", "wss://api.example.com/ws"],
    ["example.com", false, "http://example.com", "ws://example.com/ws"],
    ["example.com", true, "https://example.com", "wss://example.com/ws"],
    ["192.168.1.20", false, "http://192.168.1.20", "ws://192.168.1.20/ws"],
    ["192.168.1.20", true, "https://192.168.1.20", "wss://192.168.1.20/ws"],
    ["http://example.com:80/", true, "http://example.com", "ws://example.com/ws"],
    ["https://multica.example.invalid", false, "https://multica.example.invalid", "wss://multica.example.invalid/ws"],
    [" HTTPS://example.com/ ", false, "https://example.com", "wss://example.com/ws"],
    ["https://example.com:8443", false, "https://example.com:8443", "wss://example.com:8443/ws"],
    ["[::1]", true, "https://[::1]", "wss://[::1]/ws"],
    ["http://[::1]:80", true, "http://[::1]", "ws://[::1]/ws"],
    ["[::1]:8080", false, "http://[::1]:8080", "ws://[::1]:8080/ws"],
  ])("derives the same entry point for %s", (address, https, apiUrl, wsUrl) => {
    const config = configFromServerAddress({ address, https });
    expect(config).toEqual({ schemaVersion: 1, apiUrl, appUrl: apiUrl, wsUrl });
    expect(configFromServerAddress(serverAddressFromConfig(config))).toEqual(config);
  });
  it.each(["", "evil.com/path", "user:pass@host", "host?x=y", "host#x", "host:0", "host:65536", "host:-1", "host:abc", "host:", "ho st:80", "host\\evil", "host%2fpath", "-bad.example:80", "https://host/path", "https://host//", "https://host?", "https://host#", "https://user@host", "https://host:", "https://host:65536", "https://host:0", "http:///host", "//host", "ftp://host", "::1", "https://", "[::::]"])("rejects %s", (address) => {
    expect(() => configFromServerAddress({ address, https: false })).toThrow("invalid_address");
  });
  it("prefills the company HTTPS origin without a required port", () => {
    expect(configFromServerAddress(DEFAULT_SERVER_ADDRESS)).toEqual({
      schemaVersion: 1, apiUrl: "https://multica.example.invalid",
      appUrl: "https://multica.example.invalid", wsUrl: "wss://multica.example.invalid/ws",
    });
  });
  it("omits default ports when showing saved settings", () => {
    expect(serverAddressFromConfig(configFromServerAddress({ address: "https://host:443", https: false })))
      .toEqual({ address: "host", https: true });
    expect(serverAddressFromConfig(configFromServerAddress({ address: "http://host:80", https: true })))
      .toEqual({ address: "host", https: false });
  });
  it.each([null, [], "host", { address: "host", https: "false" }])("rejects malformed IPC input %j", (input) => {
    expect(() => configFromServerAddress(input)).toThrow("invalid_address");
  });
});
