import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import { configStore } from "@multica/core/config";
import enCommon from "../../locales/en/common.json";
import enSkills from "../../locales/en/skills.json";

const TEST_RESOURCES = {
  en: { common: enCommon, skills: enSkills },
};

const mockSearchSkillHub = vi.hoisted(() => vi.fn());
const mockImportSkill = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", () => ({
  api: {
    searchSkillHub: (...args: unknown[]) => mockSearchSkillHub(...args),
    importSkill: (...args: unknown[]) => mockImportSkill(...args),
    importSkillArchive: vi.fn(),
  },
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}));

import { SkillCreateMenu } from "./skill-list-controls";
import { CreateSkillDialog } from "./create-skill-dialog";

const SEARCH_RESULT = {
  items: [
    {
      namespace: "v5-dev",
      slug: "demo",
      display_name: "Demo",
      summary: "A demo skill",
      visibility: "PUBLIC",
      version: "1.5.0",
      download_count: 3,
    },
  ],
  total: 1,
  page: 0,
  size: 20,
};

function renderDialog(onCreated = vi.fn(), onClose = vi.fn()) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return {
    onCreated,
    onClose,
    ...render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <CreateSkillDialog method="skillhub" onClose={onClose} onCreated={onCreated} />
        </QueryClientProvider>
      </I18nProvider>,
    ),
  };
}

describe("CreateSkillDialog SkillHub install", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    configStore.getState().setSkillHubBaseUrl("https://skillhub.example.com");
    mockSearchSkillHub.mockResolvedValue(SEARCH_RESULT);
    mockImportSkill.mockResolvedValue({
      id: "skill-1",
      workspace_id: "ws-1",
      name: "demo",
      description: "A demo skill",
      content: "# Demo",
      config: {},
      files: [],
      created_by: null,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    });
  });

  afterEach(() => {
    configStore.getState().setSkillHubBaseUrl("");
  });

  it("searches the registry and installs the pinned version", async () => {
    const { onCreated } = renderDialog();


    await waitFor(() => expect(mockSearchSkillHub).toHaveBeenCalled());
    const row = await screen.findByRole("button", { name: /Demo/i });
    fireEvent.click(row);

    await waitFor(() =>
      expect(mockImportSkill).toHaveBeenCalledWith({
        url: "@v5-dev/demo@1.5.0",
      }),
    );
    await waitFor(() => expect(onCreated).toHaveBeenCalled());
  });

  it("shows the configured registry as a link in the header", async () => {
    renderDialog();
    expect(
      await screen.findByRole("button", { name: "skillhub.example.com" }),
    ).toBeInTheDocument();
  });

  it("appends the next page and reports the registry total", async () => {
    const item = (slug: string) => ({
      namespace: "v5-dev",
      slug,
      display_name: slug,
      summary: "",
      visibility: "PUBLIC",
      version: "1.0.0",
      download_count: 0,
    });
    mockSearchSkillHub.mockImplementation(
      (params: { page?: number } = {}) =>
        Promise.resolve(
          (params.page ?? 0) === 0
            ? { items: [item("demo-a"), item("demo-b")], total: 3, page: 0, size: 20 }
            : { items: [item("demo-c")], total: 3, page: 1, size: 20 },
        ),
    );

    renderDialog();

    await screen.findByText("demo-a");
    expect(screen.getByText("2 of 3")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Load more/i }));
    await waitFor(() =>
      expect(mockSearchSkillHub).toHaveBeenCalledWith(
        expect.objectContaining({ page: 1 }),
      ),
    );
    await screen.findByText("demo-c");
    expect(screen.queryByRole("button", { name: /Load more/i })).toBeNull();
  });

  it("shows the entry only for a configured registry", async () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <SkillCreateMenu onCreate={vi.fn()} trigger={<button>New</button>} />
      </I18nProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "New" }));
    await screen.findByRole("menuitem", { name: /Install from SkillHub/i });
    act(() => configStore.getState().setSkillHubBaseUrl(""));
    expect(screen.queryByRole("menuitem", { name: /Install from SkillHub/i })).toBeNull();
  });
});
