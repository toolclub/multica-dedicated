import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { createEnDict } from "@/features/landing/i18n/en";
import { managedDesktopRelease } from "@/features/landing/utils/managed-release";
vi.mock("@/features/landing/i18n", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/features/landing/i18n")>()),
  useLocale: () => ({ t: createEnDict() }),
}));
import { DownloadClient } from "./download-client";

it("offers only local packages and setup/checksum information for managed releases", async () => {
  const managed = managedDesktopRelease({ DESKTOP_DOWNLOAD_BASE_URL: "/desktop-downloads", DESKTOP_DOWNLOAD_VERSION: "0.0.0-g33e4500" })!;
  render(<DownloadClient release={managed.release} managedBaseUrl={managed.baseUrl} />);
  await screen.findByText("LDAP employee desktop");
  expect(screen.getByRole("link", { name: "SHA-256 checksums" })).toHaveAttribute("href", "/desktop-downloads/SHA256SUMS");
  const links = screen.getAllByRole("link").map((link) => link.getAttribute("href"));
  expect(links.filter((href) => /\.(dmg|zip|exe|AppImage|deb|rpm)$/.test(href ?? ""))).toHaveLength(12);
  expect(links.every((href) => href?.startsWith("/desktop-downloads/"))).toBe(true);
  expect(screen.queryByText(/curl.*multica|View all releases/)).not.toBeInTheDocument();
});
