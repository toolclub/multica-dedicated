import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import {
  installationSchema,
  operationSchema,
} from "@multica/core/seeyon/agents";
import translations from "../../locales/en/agents.json";
import { OperationNavigation, RuntimeRecords } from "./runtime-records";
vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (select: (v: typeof translations) => string) => select(translations),
  }),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agentDetail: (id: string) => `/ws/agents/${id}`,
  }),
}));
vi.mock("../../navigation", () => ({
  AppLink: ({
    href,
    children,
  }: {
    href: string;
    children: React.ReactNode;
  }) => <a href={href}>{children}</a>,
}));
vi.mock("./agent-capability-inventory", () => ({
  AgentCapabilityInventory: ({
    agentId,
    defaultOpen,
  }: {
    agentId: string;
    defaultOpen: boolean;
  }) => (
    <div
      data-testid="inventory"
      data-agent={agentId}
      data-open={String(defaultOpen)}
    />
  ),
}));
afterEach(cleanup);
const runtime = (id: string) => ({
  id,
  name: "Codex (machine)",
  custom_name: "My computer",
  provider: "codex",
});
const operation = (id: string, runtimeId: string) =>
  operationSchema.parse({
    id,
    owner_id: "me",
    workspace_id: "ws",
    kind: "install",
    state: "failed",
    selection: {
      name: `Agent ${id}`,
      local_root: `/work/${id}`,
      runtime_id: runtimeId,
    },
    created_at: "2026-11-02T00:00:00Z",
  });
it("keeps identically named runtimes in separate groups and preserves missing-runtime history", () => {
  const onOperation = vi.fn();
  const ops = [
    operation("one", "a"),
    operation("two", "b"),
    operation("three", "removed"),
  ];
  const { container } = render(
    <OperationNavigation
      operations={ops}
      runtimes={[runtime("a"), runtime("b")]}
      activeId="two"
      onOperation={onOperation}
    />,
  );
  const groups = container.querySelectorAll("details");
  expect(groups).toHaveLength(3);
  expect(within(groups[0]!).getByText("Agent one")).toBeInTheDocument();
  expect(within(groups[0]!).queryByText("Agent two")).not.toBeInTheDocument();
  expect(screen.getByText("Runtime unavailable")).toBeInTheDocument();
  const active = screen.getByRole("button", { name: /Agent two/ });
  expect(active).toHaveAttribute("aria-current", "true");
  fireEvent.click(screen.getByRole("button", { name: /Agent three/ }));
  expect(onOperation).toHaveBeenCalledWith("three");
});
it("opens installation details on demand and links to its actual operation", () => {
  const i = installationSchema.parse({
    agent_id: "a",
    name: "Installed agent",
    workspace_id: "ws",
    runtime_id: "r",
    local_root: "/work/agent",
    listing_id: "l",
    release_id: "release",
    operation_id: "op",
    version: 2,
    product_line: "comi",
    package_sha256: "hash",
  });
  const onOperation = vi.fn();
  render(
    <RuntimeRecords
      mode="installed"
      installations={[i]}
      operations={[]}
      runtimes={[runtime("r")]}
      userId="me"
      wsId="ws"
      onOperation={onOperation}
    />,
  );
  expect(screen.getByRole("table")).toBeInTheDocument();
  expect(screen.queryByTestId("inventory")).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Installed agent" }));
  expect(screen.queryByTestId("inventory")).not.toBeInTheDocument();
  expect(screen.getByRole("link", {name: "Open agent"})).toHaveAttribute("href", "/ws/agents/a?view=inventory");
  fireEvent.click(screen.getByRole("button", { name: "View progress" }));
  expect(onOperation).toHaveBeenCalledWith("op");
  fireEvent.click(
    screen.getByRole("button", { name: "Back to my installations" }),
  );
  expect(screen.getByRole("table")).toBeInTheDocument();
});
