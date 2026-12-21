import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

vi.mock("../../../shared/distribution-policy", () => ({ MANAGED_DISTRIBUTION: false }));

const mocks = vi.hoisted(() => ({
  downloadUpdate: vi.fn(),
  installUpdate: vi.fn(),
  getPreferences: vi.fn(),
  setAutomaticUpdates: vi.fn(),
  checkForUpdates: vi.fn(),
  openExternal: vi.fn(),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
}));

const translations = {
  auto_save: { toast_saved: "Settings saved" },
  desktop: {
    updates: {
      title: "Updates",
      description: "Update preferences",
      current_version: "Current version",
      automatic_updates_title: "Automatic background updates",
      automatic_updates_description: "Download updates in the background",
      automatic_updates_save_failed: "Failed to save update settings",
      check_section_title: "Check for updates",
      check_section_description: "Check manually",
      up_to_date: "Up to date",
      downloading: "Downloading v{{version}}",
      check_now: "Check now",
      checking: "Checking",
      notif_ready: "Ready v{{version}}",
      notif_restart: "Restart now",
      open_download_page: "Download page",
    },
  },
};

vi.mock("@multica/views/i18n", () => ({
  useT: () => ({
    t: (
      selector: (resources: typeof translations) => string,
      values?: Record<string, string>,
    ) => {
      const template = selector(translations);
      return Object.entries(values ?? {}).reduce(
        (result, [key, value]) => result.replace(`{{${key}}}`, value),
        template,
      );
    },
  }),
}));

vi.mock("sonner", () => ({
  toast: {
    success: mocks.toastSuccess,
    error: mocks.toastError,
  },
}));

import { UpdatesSettingsTab } from "./updates-settings-tab";

describe("UpdatesSettingsTab", () => {
  beforeEach(() => {
    mocks.getPreferences.mockReset().mockResolvedValue({
      automaticUpdates: true,
    });
    mocks.setAutomaticUpdates.mockReset();
    mocks.checkForUpdates.mockReset();
    mocks.toastSuccess.mockReset();
    mocks.toastError.mockReset();

    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        appInfo: { version: "1.2.3" },
        openExternal: mocks.openExternal,
        runtimeConfig: {
          ok: true,
          config: { appUrl: "https://multica.example.invalid" },
        },
      },
    });
    Object.defineProperty(window, "updater", {
      configurable: true,
      value: {
        getPreferences: mocks.getPreferences,
        setAutomaticUpdates: mocks.setAutomaticUpdates,
        checkForUpdates: mocks.checkForUpdates,
        downloadUpdate: mocks.downloadUpdate,
        installUpdate: mocks.installUpdate,
        onUpdateAvailable: () => vi.fn(),
        onDownloadProgress: () => vi.fn(),
        onUpdateDownloaded: () => vi.fn(),
      },
    });
  });

  it("offers restart for an update downloaded before the tab opened", async () => {
    window.updater.getDownloadState = async () => ({ status: "downloaded", version: "1.2.4" });
    render(<UpdatesSettingsTab />);
    fireEvent.click(await screen.findByRole("button", { name: "Restart now" }));
    expect(mocks.installUpdate).toHaveBeenCalledOnce();
    expect(mocks.downloadUpdate).not.toHaveBeenCalled();
  });

  it("loads the persisted preference and saves changes from the switch", async () => {
    mocks.getPreferences.mockResolvedValue({ automaticUpdates: false });
    mocks.setAutomaticUpdates.mockResolvedValue({ automaticUpdates: true });
    render(<UpdatesSettingsTab />);

    const toggle = screen.getByRole("switch", {
      name: "Automatic background updates",
    });
    // The switch renders as <span role="switch">, so jest-dom's toBeEnabled()
    // treats it as always enabled and does not actually wait for getPreferences
    // to resolve. Wait on the persisted value being reflected instead, which
    // deterministically holds until the loaded preference (false) is applied.
    await waitFor(() => expect(toggle).not.toBeChecked());

    fireEvent.click(toggle);

    await waitFor(() => {
      expect(mocks.setAutomaticUpdates).toHaveBeenCalledWith(true);
      expect(toggle).toBeChecked();
    });
    expect(mocks.toastSuccess).toHaveBeenCalledWith("Settings saved", {
      id: "settings-auto-save",
    });
  });

  it("opens the deployment download page from the updates row", () => {
    render(<UpdatesSettingsTab />);

    fireEvent.click(screen.getByRole("button", { name: "Download page" }));
    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://multica.example.invalid/download",
    );
  });
});
