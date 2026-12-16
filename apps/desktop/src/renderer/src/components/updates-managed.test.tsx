import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

const strings = {
  desktop: {
    updates: {
      title: "Updates",
      description: "Managed builds update from this deployment's own feed.",
      current_version: "Current version",
      automatic_updates_title: "Automatic updates",
      automatic_updates_description: "Check in the background.",
      check_section_title: "Check for updates",
      check_section_description: "Check manually",
      check_now: "Check now",
      checking: "Checking",
      up_to_date: "You're up to date",
      downloading: "Downloading v{{version}}",
    },
  },
  auto_save: { toast_saved: "Saved" },
};
vi.mock("@multica/views/i18n", () => ({
  useT: () => ({ t: (selector: (value: typeof strings) => string) => selector(strings) }),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

// Managed distribution: the same tab must reach the updater IPC (both the
// electron-updater path on Windows/Linux and the macOS payload flow register
// `updater:*`), so the user can check for updates.
vi.mock("../../../shared/distribution-policy", () => ({ MANAGED_DISTRIBUTION: true }));

import { UpdatesSettingsTab } from "./updates-settings-tab";

describe("managed updates settings", () => {
  it("offers current version, automatic updates, and a manual check", async () => {
    const checkForUpdates = vi.fn().mockResolvedValue({
      ok: true,
      currentVersion: "1.0.0-ldap",
      latestVersion: "1.0.0-ldap",
      available: false,
    });
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: { appInfo: { version: "1.0.0-ldap" } },
    });
    Object.defineProperty(window, "updater", {
      configurable: true,
      value: {
        getPreferences: () => Promise.resolve({ automaticUpdates: true }),
        setAutomaticUpdates: (enabled: boolean) =>
          Promise.resolve({ automaticUpdates: enabled }),
        checkForUpdates,
        downloadUpdate: vi.fn(),
        installUpdate: vi.fn(),
        onUpdateAvailable: () => vi.fn(),
        onDownloadProgress: () => vi.fn(),
        onUpdateDownloaded: () => vi.fn(),
      },
    });

    render(<UpdatesSettingsTab />);

    expect(screen.getByText("v1.0.0-ldap")).toBeInTheDocument();
    expect(await screen.findByRole("switch")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Check now" }));
    await waitFor(() => expect(checkForUpdates).toHaveBeenCalledTimes(1));
    expect(await screen.findByText("You're up to date")).toBeInTheDocument();
  });
});
