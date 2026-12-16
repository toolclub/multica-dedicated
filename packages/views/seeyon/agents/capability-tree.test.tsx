import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import en from "../../locales/en/agents.json";
import { CapabilityTree } from "./capability-tree";

const explorer = vi.hoisted(() => vi.fn());
vi.mock("./maintenance-explorer", () => ({
  MaintenanceExplorer: (props: Record<string, unknown>) => {
    explorer(props);
    return <div>Published package tree</div>;
  },
}));
vi.mock("../../i18n", () => ({
  useT: () => ({ t: (select: (v: typeof en) => string) => select(en) }),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ agentDetail: (id: string) => `/ws/agents/${id}` }),
}));
vi.mock("../../navigation", () => ({
  AppLink: ({ href, children }: { href: string; children: React.ReactNode }) => <a href={href}>{children}</a>,
}));
afterEach(() => { cleanup(); vi.clearAllMocks(); });

it("keeps Plaza on the published package and links installed agents directly", () => {
  const installation = {
    agentId: "installed", name: "My agent", workspaceId: "ws", runtimeId: "rt",
    localRoot: "/work", listingId: "listing", releaseId: "old", operationId: "op",
    version: 1, productLine: "comi", packageSha256: "hash",
  };
  render(<CapabilityTree listing={{ id: "listing", releaseId: "latest", version: 2 }} userId="me" wsId="ws" installations={[
    installation,
    { ...installation, agentId: "foreign", workspaceId: "other" },
    { ...installation, agentId: "another", listingId: "other" },
  ]} />);
  expect(screen.getByText("Published package tree")).toBeVisible();
  expect(explorer).toHaveBeenLastCalledWith({ listing: { id: "listing", releaseId: "latest", version: 2 }, userId: "me", wsId: "ws" });
  expect(screen.queryByRole("combobox")).not.toBeInTheDocument();
  const links = screen.getAllByRole("link");
  expect(links).toHaveLength(1);
  expect(links[0]).toHaveAttribute("href", "/ws/agents/installed?view=inventory");
  expect(links[0]).toHaveTextContent("My agent");
});
