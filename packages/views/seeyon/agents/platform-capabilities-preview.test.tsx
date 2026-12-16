import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import en from "../../locales/en/agents.json";
import { PlatformCapabilitiesPreview } from "./platform-capabilities-preview";

vi.mock("../../i18n", () => ({ useT: () => ({ t: (select: (v: typeof en) => string) => select(en) }) }));
vi.mock("@multica/core/paths", () => ({ useWorkspacePaths: () => ({ settings: () => "/engineering/settings" }) }));
vi.mock("../../navigation", () => ({ AppLink: ({ href, children }: { href: string; children: React.ReactNode }) => <a href={href}>{children}</a> }));
afterEach(cleanup);

it("shows native install capabilities and the recipient variable setup link", () => {
  render(<PlatformCapabilitiesPreview skills={[{ name: "Source review", directory: "review" }]} mcpServers={{ docs: { url: "https://docs.example/mcp", headers: { Authorization: "Bearer ${DOCS_TOKEN}" } } }} />);
  expect(screen.getByText("Source review")).toBeVisible();
  expect(screen.getByText("MCP · docs")).toBeVisible();
  expect(screen.getByText("DOCS_TOKEN")).toBeVisible();
  expect(screen.getByRole("link", { name: en.plaza.platform.configure_variables })).toHaveAttribute("href", "/engineering/settings?tab=variables");
});
