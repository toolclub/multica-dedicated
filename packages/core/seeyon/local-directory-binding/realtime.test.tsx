// @vitest-environment jsdom
import type { ReactNode } from "react";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { setApiInstance } from "../../api";
import type { ApiClient } from "../../api/client";
import type { WSClient } from "../../api/ws-client";
import { COALESCED_REFRESH_WINDOW_MS } from "../../realtime/coalesced-refresh";
import { projectResourcesOptions } from "../../projects/resource-queries";
import { useRealtimeSync, type RealtimeSyncStores } from "../../realtime/use-realtime-sync";

vi.mock("../../platform/workspace-storage", () => ({
  getCurrentWsId: () => "ws-one",
  getCurrentSlug: () => "one",
  createWorkspaceAwareStorage: (adapter: unknown) => adapter,
  registerForWorkspaceRehydration: () => {},
}));
vi.mock("../../paths", () => ({ useHasOnboarded: () => true, resolvePostAuthDestination: () => "/" }));
afterEach(() => { cleanup(); vi.restoreAllMocks(); });

it.each(["created", "updated", "deleted"])("refreshes the current workspace's resources on project_resource:%s", async (action) => {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const listProjectResources = vi.fn(async () => ({ resources: [], total: 0 }));
  setApiInstance({ listProjectResources } as unknown as ApiClient);
  let deliver!: (payload: unknown) => void;
  const ws = {
    on: (type: string, handler: typeof deliver) => {
      if (type === `project_resource:${action}`) deliver = handler;
      return () => {};
    },
    onAny: () => () => {},
    onReconnect: () => () => {},
  } as unknown as WSClient;
  const stores = { authStore: { getState: () => ({ user: { id: "alice" } }) } } as unknown as RealtimeSyncStores;
  function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  }
  renderHook(() => {
    useQuery(projectResourcesOptions("ws-one", "p1"));
    useQuery(projectResourcesOptions("ws-two", "p2"));
    useRealtimeSync(ws, stores);
  }, { wrapper: Wrapper });
  await waitFor(() => expect(listProjectResources).toHaveBeenCalledTimes(2));
  listProjectResources.mockClear();
  await act(async () => { deliver({ project_id: "p1" }); });
  await waitFor(() => expect(listProjectResources).toHaveBeenCalledTimes(1), { timeout: COALESCED_REFRESH_WINDOW_MS + 1500 });
  expect(listProjectResources).toHaveBeenCalledWith("p1");
});
