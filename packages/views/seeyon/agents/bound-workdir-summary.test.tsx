import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen } from "@testing-library/react";
import type { Agent } from "@multica/core/types";
import { afterEach, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { BoundWorkdirSummary } from "./bound-workdir-summary";

const request = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { requestJSON: request },
}));

afterEach(() => {
  cleanup();
  request.mockReset();
});

function renderSummary(binding: object, installationRoot?: string) {
  request.mockResolvedValue({
    runtime_id: "runtime",
    revision: "",
    configured: false,
    can_manage: true,
    can_bind: true,
    path: "",
    ...binding,
  });
  const onOpenSettings = vi.fn();
  renderWithI18n(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <BoundWorkdirSummary
        agent={{ id: "agent", runtime_id: "runtime" } as Agent}
        userId="viewer"
        wsId="workspace"
        installationRoot={installationRoot}
        onOpenSettings={onOpenSettings}
      />
    </QueryClientProvider>,
    { locale: "zh-Hans" },
  );
  return onOpenSettings;
}

it("shows the bound path as plain text", async () => {
  renderSummary({ path: "/workspace/team", configured: true });
  expect(await screen.findByText("/workspace/team")).toBeInTheDocument();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByRole("button")).toBeNull();
});

it("opens settings for a manager when the directory is empty", async () => {
  const open = renderSummary({});
  expect(await screen.findByText("未绑定目录")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "前往设置" }));
  expect(open).toHaveBeenCalledOnce();
});

it("shows the empty state without a shortcut to viewers without management rights", async () => {
  renderSummary({ can_manage: false, can_bind: false });
  expect(await screen.findByText("未绑定目录")).toBeInTheDocument();
  expect(screen.queryByRole("button")).toBeNull();
});

it("shows the installation path for a managed installation", async () => {
  renderSummary({ reason: "bound_workdir_installation_managed", can_bind: false }, "/workspace/installed");
  expect(await screen.findByText("/workspace/installed")).toBeInTheDocument();
  expect(screen.queryByText("未绑定目录")).toBeNull();
  expect(screen.queryByRole("button")).toBeNull();
});
