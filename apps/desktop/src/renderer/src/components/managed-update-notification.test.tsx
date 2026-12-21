import { act, fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import settings from "@multica/views/locales/en/settings.json";

import { ManagedUpdateNotification } from "./managed-update-notification";

type Listener<T> = (info: T) => void;

const mocks = vi.hoisted(() => ({
  downloadUpdate: vi.fn(),
  installUpdate: vi.fn(),
  openExternal: vi.fn(),
}));

function mount() {
  return render(
    <I18nProvider locale="en" resources={{ en: { settings } }}>
      <ManagedUpdateNotification />
    </I18nProvider>,
  );
}

describe("ManagedUpdateNotification", () => {
  let available: Listener<{ version: string }>;
  let downloaded: Listener<{ version: string }>;

  beforeEach(() => {
    mocks.downloadUpdate.mockReset().mockResolvedValue({ ok: true });
    mocks.installUpdate.mockReset().mockResolvedValue(undefined);
    mocks.openExternal.mockReset().mockResolvedValue(undefined);

    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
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
        onUpdateAvailable: (listener: Listener<{ version: string }>) => {
          available = listener;
          return vi.fn();
        },
        onDownloadProgress: () => vi.fn(),
        onUpdateDownloaded: (listener: Listener<{ version: string }>) => {
          downloaded = listener;
          return vi.fn();
        },
        downloadUpdate: mocks.downloadUpdate,
        installUpdate: mocks.installUpdate,
      },
    });
  });

  it("prompts on an available update and downloads only when asked", () => {
    mount();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();

    act(() => available({ version: "0.4.44-ldap.20260923.7" }));
    expect(screen.getByText("Update available")).toBeInTheDocument();
    expect(mocks.downloadUpdate).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Download" }));
    expect(mocks.downloadUpdate).toHaveBeenCalledTimes(1);
  });

  it("installs from the primary action once downloaded", () => {
    mount();
    act(() => downloaded({ version: "0.4.44-ldap.20260923.7" }));

    fireEvent.click(screen.getByRole("button", { name: "Restart now" }));
    expect(mocks.installUpdate).toHaveBeenCalledTimes(1);

    // The upstream multica.ai changelog link is gone: LDAP versions do not
    // exist there, so the deployment download page is the only external link.
    expect(
      screen.queryByRole("button", { name: "See changelog" }),
    ).not.toBeInTheDocument();
    expect(mocks.openExternal).not.toHaveBeenCalledWith(
      "https://multica.ai/changelog#release-0-4-44-ldap-20260923-7",
    );
  });

  it("renders centered and links the deployment download page", () => {
    mount();
    act(() => available({ version: "0.6.0-ldap.20261007.1" }));

    // Centered overlay: the container spans the viewport and centers its
    // card, replacing the old bottom-right corner toast.
    const overlay = screen.getByText("Update available").closest(
      "div.fixed.inset-0",
    );
    expect(overlay).not.toBeNull();
    expect(overlay).toHaveClass("flex", "items-center", "justify-center");

    fireEvent.click(screen.getByRole("button", { name: "Download page" }));
    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://multica.example.invalid/download",
    );
  });

  it("hides the download-page button when the runtime config failed", () => {
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        openExternal: mocks.openExternal,
        runtimeConfig: { ok: false, error: { message: "broken" } },
      },
    });
    mount();
    act(() => available({ version: "0.6.0-ldap.20261007.1" }));

    expect(
      screen.queryByRole("button", { name: "Download page" }),
    ).not.toBeInTheDocument();
  });

  it("closes visibly and stays closed for the same version", () => {
    mount();
    act(() => available({ version: "0.6.0-ldap.20261019.3" }));

    const dismiss = screen.getByRole("button", { name: "Dismiss update prompt" });
    // The close affordance must be inside the card, not at the viewport corner.
    expect(dismiss.closest("div.relative")).not.toBeNull();
    fireEvent.click(dismiss);
    expect(screen.queryByText("Update available")).not.toBeInTheDocument();

    // The hourly check announcing the same version must not reopen it.
    act(() => available({ version: "0.6.0-ldap.20261019.3" }));
    expect(screen.queryByText("Update available")).not.toBeInTheDocument();

    // A newer version earns a fresh prompt.
    act(() => available({ version: "0.6.0-ldap.20261019.5" }));
    expect(screen.getByText("Update available")).toBeInTheDocument();
  });

  it("still asks to restart when a dismissed prompt's download completes", () => {
    mount();
    act(() => available({ version: "0.6.0-ldap.20261019.5" }));
    fireEvent.click(screen.getByRole("button", { name: "Dismiss update prompt" }));
    expect(screen.queryByText("Update available")).not.toBeInTheDocument();

    act(() => downloaded({ version: "0.6.0-ldap.20261019.5" }));
    expect(screen.getByText("Update ready")).toBeInTheDocument();
  });

  it("closes with Escape", () => {
    mount();
    act(() => available({ version: "0.6.0-ldap.20261019.3" }));
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByText("Update available")).not.toBeInTheDocument();
  });

});
