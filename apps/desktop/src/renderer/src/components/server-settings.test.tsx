import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import settings from "@multica/views/locales/en/settings.json";
import { ServerSettingsButton, ServerSettingsTab } from "./server-settings";

const switchServer = vi.fn();
function mount(element = <ServerSettingsButton />) {
  return render(<I18nProvider locale="en" resources={{ en: { settings } }}>{element}</I18nProvider>);
}

beforeEach(() => {
  switchServer.mockReset().mockResolvedValue(undefined);
  localStorage.clear();
  Object.defineProperty(window, "desktopAPI", { configurable: true, value: {
    runtimeConfig: { ok: false, error: { message: "setup required" } },
    canConfigureServer: true,
    windowContext: { kind: "main" },
    switchServer,
  }});
});

describe("server settings", () => {
  it("prefills and saves the company HTTPS URL without a port", async () => {
    mount(<ServerSettingsTab />);
    expect(screen.getByLabelText("Server address")).toHaveValue("https://multica.example.invalid");
    expect(screen.getByRole("switch", { name: "Use HTTPS" })).toBeChecked();
    fireEvent.click(screen.getByRole("button", { name: "Save and restart" }));
    await waitFor(() => expect(switchServer).toHaveBeenCalledWith({ address: "https://multica.example.invalid", https: true }, null));
  });
  it("keeps a pasted scheme and the HTTPS switch consistent", async () => {
    mount(<ServerSettingsTab />);
    fireEvent.change(screen.getByLabelText("Server address"), { target: { value: "http://host" } });
    expect(screen.getByRole("switch", { name: "Use HTTPS" })).not.toBeChecked();
    fireEvent.click(screen.getByRole("switch", { name: "Use HTTPS" }));
    expect(screen.getByLabelText("Server address")).toHaveValue("https://host");
    fireEvent.click(screen.getByRole("button", { name: "Save and restart" }));
    await waitFor(() => expect(switchServer).toHaveBeenCalledWith({ address: "https://host", https: true }, null));
  });
  it("preserves an existing custom server instead of using the default", () => {
    window.desktopAPI.runtimeConfig = { ok: true, config: {
      schemaVersion: 1, apiUrl: "http://old.example:8080", appUrl: "http://old.example:8080", wsUrl: "ws://old.example:8080/ws",
    }};
    mount(<ServerSettingsTab />);
    expect(screen.getByLabelText("Server address")).toHaveValue("old.example:8080");
    expect(screen.getByRole("switch", { name: "Use HTTPS" })).not.toBeChecked();
  });
  it("is available before login and submits a host and port", async () => {
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Server settings" }));
    fireEvent.click(screen.getByRole("switch", { name: "Use HTTPS" }));
    fireEvent.change(screen.getByLabelText("Server address"), { target: { value: "192.168.1.20:28198" } });
    fireEvent.click(screen.getByRole("button", { name: "Save and restart" }));
    await waitFor(() => expect(switchServer).toHaveBeenCalledWith({ address: "192.168.1.20:28198", https: false }, null));
    expect(screen.getByRole("button", { name: "Saving and restarting..." })).toBeDisabled();
  });
  it("passes the current session to main for revocation when changing settings", async () => {
    localStorage.setItem("multica_token", "old-test-token");
    mount(<ServerSettingsTab />);
    fireEvent.change(screen.getByLabelText("Server address"), { target: { value: "ldap.example:8443" } });
    fireEvent.click(screen.getByRole("button", { name: "Save and restart" }));
    await waitFor(() => expect(switchServer).toHaveBeenCalledWith({ address: "ldap.example:8443", https: true }, "old-test-token"));
  });
  it("shows invalid input without invoking main", async () => {
    mount(<ServerSettingsTab />);
    fireEvent.change(screen.getByLabelText("Server address"), { target: { value: "https://example.com/path" } });
    fireEvent.click(screen.getByRole("button", { name: "Save and restart" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Enter a valid");
    expect(switchServer).not.toHaveBeenCalled();
  });
  it("keeps the form retryable when main cannot save", async () => {
    switchServer.mockRejectedValue(new Error("EACCES"));
    mount(<ServerSettingsTab />);
    fireEvent.change(screen.getByLabelText("Server address"), { target: { value: "ldap.example:8080" } });
    fireEvent.click(screen.getByRole("button", { name: "Save and restart" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not switch servers");
    expect(screen.getByRole("button", { name: "Save and restart" })).toBeEnabled();
  });
  it("does not write development configuration", () => {
    window.desktopAPI.canConfigureServer = false;
    mount(<ServerSettingsTab />);
    expect(screen.getByRole("button", { name: "Save and restart" })).toBeDisabled();
  });
});
