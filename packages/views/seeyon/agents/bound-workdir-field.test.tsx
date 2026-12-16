import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";
import { BoundWorkdirField } from "./bound-workdir-field";

const request = vi.hoisted(() => vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>());
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { requestJSON: request },
}));

afterEach(() => {
  cleanup();
  request.mockReset();
});

it("reloads a conflicting binding before allowing another unbind", async () => {
  const original = { runtime_id: "runtime", revision: "first", configured: true, can_bind: true, path: "/first" };
  request
    .mockResolvedValueOnce(original)
    .mockRejectedValueOnce(new ApiError("bound_workdir_changed", 409, "Conflict"))
    .mockResolvedValueOnce({ ...original, revision: "second", path: "/second" })
    .mockResolvedValueOnce({ ...original, revision: "", configured: false, path: "" });

  renderWithI18n(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <BoundWorkdirField wsId="workspace" viewerId="owner" agentId="agent" runtimeId="runtime" confined={false} />
    </QueryClientProvider>,
    { locale: "zh-Hans" },
  );

  fireEvent.click(await screen.findByRole("button", { name: "解除绑定" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("绑定已变更");
  expect(screen.getByRole("button", { name: "解除绑定" })).toBeDisabled();

  fireEvent.click(screen.getByRole("button", { name: "重新加载绑定" }));
  await screen.findByDisplayValue("/second");
  fireEvent.click(screen.getByRole("button", { name: "解除绑定" }));
  await screen.findByDisplayValue("");
  expect(JSON.parse(String(request.mock.calls.at(-1)?.[1]?.body))).toMatchObject({
    path: "", expected_revision: "second",
  });
});

it.each([
  { canManage: true, sharedPaths: null, control: "textbox" },
  { canManage: true, sharedPaths: ["/shared"], control: "combobox" },
  { canManage: false, sharedPaths: null, control: "textbox" },
])("renders server-granted controls for another member: $control $canManage", async ({ canManage, sharedPaths, control }) => {
  request.mockResolvedValue({
    runtime_id: "runtime", revision: "current", configured: true, path: "/shared",
    can_bind: canManage, can_manage: canManage, shared_paths: sharedPaths,
  });
  renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <BoundWorkdirField wsId="workspace" viewerId="member" agentId="agent" runtimeId="runtime" confined={false} />
    </QueryClientProvider>,
    { locale: "zh-Hans" },
  );
  const field = await screen.findByRole(control, { name: "绑定工作目录" });
  expect(field).toHaveValue("/shared");
  if (canManage) {
    expect(field).toBeEnabled();
    expect(screen.getByRole("button", { name: "解除绑定" })).toBeEnabled();
  } else {
    expect(field).toBeDisabled();
    expect(screen.queryByRole("button", { name: "解除绑定" })).toBeNull();
  }
});
