import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { listingSchema, plazaApi } from "@multica/core/seeyon/agents";
import { PlazaCatalog } from "./plaza-catalog";
import en from "../../locales/en/agents.json";

const request = vi.hoisted(() => vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>());
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { requestJSON: request },
}));

vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (select: (v: typeof en) => string, vars?: { name: string }) =>
      select(en).replaceAll("{{name}}", vars?.name ?? ""),
  }),
}));
vi.mock("./capability-tree", () => ({
  CapabilityTree: () => <div>Capability snapshot</div>,
}));
vi.mock("./memory-notebook", () => ({
  MemoryNotebook: () => <div>Memory entries</div>,
}));
beforeEach(() => request.mockReset().mockResolvedValue({ roles: [] }));
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function renderCatalog() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  render(
    <QueryClientProvider client={client}>
      <PlazaCatalog
        userId="owner"
        wsId="workspace"
        installations={[]}
        onInstall={vi.fn()}
        onPublish={vi.fn()}
        onWithdraw={vi.fn()}
      />
    </QueryClientProvider>,
  );
  return client;
}

function listing(name: string) {
  return {
    id: name,
    name,
    owner_id: "owner",
    product_line: "other",
    release_id: "release",
    version: 1,
    sha256: "hash",
    requirements: {},
  };
}

it("opens another listing on its capability overview rather than retaining the previous memory tab", async () => {
  const items = ["First", "Second"].map((name) => listingSchema.parse(listing(name)));
  vi.spyOn(plazaApi, "list").mockResolvedValue({ items });
  const client = renderCatalog();
  fireEvent.click(await screen.findByRole("button", { name: "First" }));
  fireEvent.click(screen.getByRole("tab", { name: "Memory & rules" }));
  expect(screen.getByText("Memory entries")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: en.plaza.catalog.back }));
  fireEvent.click(await screen.findByRole("button", { name: "Second" }));
  expect(screen.getByText("Capability snapshot")).toBeVisible();
  expect(screen.queryByText("Memory entries")).not.toBeInTheDocument();
  client.clear();
});

it("filters by a custom tag and saves an edit from the listing details", async () => {
  let role = "tag:Frontend";
  request.mockImplementation(async (path, init) => {
    if (path === "/api/seeyon/agents/roles") return { roles: [role] };
    if (path === "/api/seeyon/agents/Engineer/role" && init?.method === "PATCH") {
      role = JSON.parse(String(init.body)).role;
      return { role };
    }
    const filter = new URL(path, "http://example.test").searchParams.get("role");
    return { items: !filter || filter === role ? [{ ...listing("Engineer"), role, can_publish: true }] : [] };
  });
  const client = renderCatalog();
  await screen.findByRole("option", { name: "Frontend" });
  fireEvent.change(screen.getByRole("combobox", { name: "Role tag" }), {
    target: { value: "tag:Frontend" },
  });
  await waitFor(() => expect(request.mock.calls.some(([path]) =>
    new URL(path, "http://example.test").searchParams.get("role") === "tag:Frontend",
  )).toBe(true));
  fireEvent.click(await screen.findByRole("button", { name: "Engineer" }));
  fireEvent.click(screen.getByRole("button", { name: "Edit tag: Frontend" }));
  const tagSearch = await screen.findByPlaceholderText("Search or create a tag...");
  fireEvent.change(tagSearch, {
    target: { value: "Code review" },
  });
  fireEvent.click(screen.getByRole("option", { name: 'Create "Code review"' }));
  expect(screen.getByRole("button", { name: "Edit tag: Code review" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_manager.save }));
  await waitFor(() => expect(screen.queryByRole("button", { name: en.plaza.memory_manager.save })).not.toBeInTheDocument());
  expect(screen.getByText("Code review")).toBeVisible();
  expect(screen.getByRole("heading", { name: "Engineer" }).parentElement)
    .toHaveTextContent("Code review");
  client.clear();
});
