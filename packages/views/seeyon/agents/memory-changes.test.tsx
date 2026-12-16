import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { agentMemoryApi } from "@multica/core/seeyon/agents";
import { MemoryChanges } from "./memory-changes";
import en from "../../locales/en/agents.json";
vi.mock("../../i18n", () => ({
  useT: () => ({ t: (select: (v: typeof en) => string) => select(en) }),
}));
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});
it.each([
  { scope: { listingId: "listing" }, title: "Public guidance updated" },
  { scope: { agentId: "agent" }, title: "Personal experience updated" },
])("loads only the selected history when expanded: $title",
  async ({ scope, title }) => {
    const events = vi
      .spyOn(agentMemoryApi, "events")
      .mockResolvedValue({
        items: [
          {
            id: "event",
            memoryId: "memory",
            title,
            action: "updated",
            actorId: "author",
            createdAt: "2026-11-10T00:00:00Z",
            previousChecksum: "before",
            checksum: "after",
          },
        ],
      });
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={client}>
        <MemoryChanges userId="owner" wsId="ws" scope={scope} />
      </QueryClientProvider>,
    );
    expect(events).not.toHaveBeenCalled();
    await act(async () => {
      fireEvent.click(screen.getByText("Recent changes"));
    });
    expect(await screen.findByText(title)).toBeVisible();
    expect(screen.getByText(/Updated · author/)).toBeInTheDocument();
    expect(events).toHaveBeenCalledExactlyOnceWith("ws", scope);
    expect(screen.queryByText("before")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /restore|version/i }),
    ).not.toBeInTheDocument();
    client.clear();
  },
);
