import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import settings from "@multica/views/locales/en/settings.json";

import { AboutTab } from "./about-tab";

const mocks = vi.hoisted(() => ({
  open: vi.fn(),
}));

// Zustand callable shape plus getState, per the views test conventions.
let configState = { serverVersion: "" };
vi.mock("@multica/core/config", () => ({
  useConfigStore: (selector: (state: typeof configState) => unknown) => selector(configState),
}));

function mount() {
  return render(
    <I18nProvider locale="en" resources={{ en: { settings } }}>
      <AboutTab />
    </I18nProvider>,
  );
}

describe("AboutTab", () => {
  beforeEach(() => {
    mocks.open.mockReset();
    vi.stubGlobal("open", mocks.open);
    configState = { serverVersion: "0.6.0-ldap.20261013.4" };
  });

  it("shows the server version and build provenance from build-info.json", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        release_version: "0.6.0-ldap.20261013.4",
        source_commit: "3c1f0dedc102f8a9eb0754435433f69553fc34bd",
        built_at: "2026-10-13T08:05:00Z",
      }),
    });
    vi.stubGlobal("fetch", fetchMock);

    mount();

    expect(screen.getByText("0.6.0-ldap.20261013.4")).toBeInTheDocument();
    await waitFor(() => {
      // Commit is truncated for display.
      expect(screen.getByText("3c1f0dedc102")).toBeInTheDocument();
      expect(screen.getByText(/2026-10-13 08:05:00/)).toBeInTheDocument();
    });
    expect(screen.getByText("Seeyon LDAP Edition")).toBeInTheDocument();
  });

  it("hides build rows when build-info.json is absent", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue({ ok: false, json: async () => null }));

    mount();

    expect(screen.getByText("0.6.0-ldap.20261013.4")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText(/UTC/)).not.toBeInTheDocument());
  });

  it("opens the same-origin download page from the action", () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue({ ok: false, json: async () => null }));

    mount();

    fireEvent.click(screen.getByRole("button", { name: /Open download page/ }));
    expect(mocks.open).toHaveBeenCalledWith("/download", "_blank", "noopener");
  });
});
