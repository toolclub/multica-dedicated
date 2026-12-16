// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  cliInstallCommands,
  ldapSetupCommands,
  quoteShell,
} from "./cli-install-commands";

describe("cliInstallCommands", () => {
  it("keeps the official installer for non-LDAP deployments", () => {
    expect(cliInstallCommands("native", "")?.unix).toContain(
      "raw.githubusercontent.com/multica-ai",
    );
  });
  it("uses the configured origin for both LDAP installers", () => {
    const commands = cliInstallCommands(
      "ldap",
      " https://multica.example.com:8443/path?q=x#y ",
    );
    expect(commands?.unix).toContain(
      "curl -fsSL 'https://multica.example.com:8443/cli-downloads/install.sh' -o \"$installer\" && bash \"$installer\" --base-url 'https://multica.example.com:8443/cli-downloads'",
    );
    expect(commands?.windows).toContain(
      "-Uri 'https://multica.example.com:8443/cli-downloads/install.ps1'",
    );
    expect(commands?.windows).toContain(
      "-BaseUrl 'https://multica.example.com:8443/cli-downloads'",
    );
  });
  it.each([
    "",
    "relative/path",
    "javascript:alert(1)",
    "https://user:pass@example.com",
  ])("fails closed for LDAP URL %s", (url) => {
    expect(cliInstallCommands("ldap", url)).toBeNull();
  });
  it("does not suggest the official installer before configuration loads", () => {
    expect(cliInstallCommands("unknown", "https://example.com")).toBeNull();
    expect(cliInstallCommands("", "")).toBeNull();
  });
  it("escapes shell quotes and discards URL paths containing shell metacharacters", () => {
    expect(quoteShell("a'$(id)")).toBe("'a'\"'\"'$(id)'");
    expect(
      cliInstallCommands("ldap", "https://example.com/a'$(id)")?.unix,
    ).not.toContain("$(id)");
    expect(
      cliInstallCommands("ldap", "https://a'b.example.com")?.windows,
    ).toContain("https://a''b.example.com/cli-downloads");
  });
  it("explicitly enables HTTP only for an HTTP deployment", () => {
    expect(cliInstallCommands("ldap", "http://example.com")?.unix).toContain(
      "--allow-http",
    );
    expect(cliInstallCommands("ldap", "http://example.com")?.windows).toContain(
      "-AllowHttp",
    );
  });
  it("uses the newly installed binary and quotes setup arguments for each shell", () => {
    const setup = ldapSetupCommands(
      "https://example.com/a'$(id)",
      "https://example.com",
    );
    expect(setup?.unix).toContain('"$HOME/.local/bin/multica" setup self-host');
    expect(setup?.unix).toContain("'https://example.com/a'\"'\"'$(id)'");
    expect(setup?.windows).toContain(
      '& "$env:LOCALAPPDATA/MulticaLDAP/bin/multica.exe"',
    );
    expect(setup?.windows).toContain("'https://example.com/a''$(id)'");
    expect(ldapSetupCommands("", "https://example.com")).toBeNull();
  });
});
