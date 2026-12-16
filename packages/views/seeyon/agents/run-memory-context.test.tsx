import { afterEach, expect, it, vi } from "vitest";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { agentMemoryApi } from "@multica/core/seeyon/agents";
import { RunMemoryContext } from "./run-memory-context";
import en from "../../locales/en/agents.json";
vi.mock("../../i18n", () => ({
  useT: () => ({ t: (select: (v: typeof en) => string) => select(en) }),
}));
const clients: QueryClient[] = [];
afterEach(() => {
  cleanup();
  clients.forEach((c) => c.clear());
  clients.length = 0;
  vi.restoreAllMocks();
  vi.useRealTimers();
});
function renderRun(active = false, existingClient?: QueryClient) {
  const client = existingClient ?? new QueryClient();
  if (!existingClient) clients.push(client);
  const element = (running: boolean, taskId = "run") => (
    <QueryClientProvider client={client}>
      <RunMemoryContext
        taskId={taskId}
        wsId="workspace"
        userId="owner"
        active={running}
      />
    </QueryClientProvider>
  );
  const view = render(element(active));
  return {
    ...view,
    client,
    rerenderRun: (running: boolean, taskId?: string) =>
      view.rerender(element(running, taskId)),
  };
}
it("shows delivery receipt without claiming the model read or applied the memories", async () => {
  vi.spyOn(agentMemoryApi, "run").mockResolvedValue({
    status: "delivered",
    capturedAt: "",
    deliveredAt: "2026-11-10T00:00:00Z",
    checksum: "hash",
    entries: [
      {
        id: "memory",
        title: "Build recovery",
        kind: "experience",
        scope: "agent",
        selected: true,
        checksum: "entryhash",
      },
    ],
  });
  renderRun();
  fireEvent.click(await screen.findByText("Memory for this run"));
  expect(screen.getByText("Build recovery")).toBeVisible();
  expect(screen.getByText("Selected for context")).toBeVisible();
  expect(screen.getByText(en.plaza.memory_manager.delivery_hint)).toBeVisible();
  expect(agentMemoryApi.run).toHaveBeenCalledWith("workspace", "run");
  expect(screen.queryByText(/^Read$|^Applied$/)).not.toBeInTheDocument();
});

it.each(["delivered", "unsupported", "not_found"])(
  "stops active-run polling after %s",
  async (status) => {
    vi.useFakeTimers();
    const fetch = vi.spyOn(agentMemoryApi, "run");
    if (status === "not_found")
      fetch.mockRejectedValue(
        Object.assign(new Error("not_found"), { status: 404 }),
      );
    else
      fetch.mockResolvedValue({
        status,
        capturedAt: "",
        deliveredAt: "",
        checksum: "hash",
        entries: [],
      });
    renderRun(true);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(fetch).toHaveBeenCalledTimes(1);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(20_000);
    });
    expect(fetch).toHaveBeenCalledTimes(1);
  },
);
it("polls a prepared run until delivery is acknowledged", async () => {
  vi.useFakeTimers();
  const fetch = vi
    .spyOn(agentMemoryApi, "run")
    .mockResolvedValueOnce({
      status: "prepared",
      capturedAt: "",
      deliveredAt: "",
      checksum: "hash",
      entries: [],
    })
    .mockResolvedValue({
      status: "delivered",
      capturedAt: "",
      deliveredAt: "",
      checksum: "hash",
      entries: [],
    });
  renderRun(true);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5_001);
  });
  expect(fetch).toHaveBeenCalledTimes(2);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(20_000);
  });
  expect(fetch).toHaveBeenCalledTimes(2);
});
it("silently omits unavailable memory records on older backends or inaccessible runs", async () => {
  const fetch = vi
    .spyOn(agentMemoryApi, "run")
    .mockRejectedValue(Object.assign(new Error("not_found"), { status: 404 }));
  const view = renderRun();
  await vi.waitFor(() => expect(fetch).toHaveBeenCalled());
  expect(view.container).toBeEmptyDOMElement();
});

it("polls an unclaimed run through preparation and delivery", async () => {
  vi.useFakeTimers();
  const metadata = { capturedAt: "", deliveredAt: "", checksum: "", entries: [] };
  const fetch = vi
    .spyOn(agentMemoryApi, "run")
    .mockResolvedValueOnce({ ...metadata, status: "pending" })
    .mockResolvedValueOnce({ ...metadata, status: "prepared" })
    .mockResolvedValue({ ...metadata, status: "delivered" });
  renderRun(true);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1);
  });
  expect(screen.getByText(/Awaiting preparation/)).toBeInTheDocument();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10_000);
  });
  expect(fetch).toHaveBeenCalledTimes(3);
  expect(screen.getByText(/Delivered/)).toBeInTheDocument();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(20_000);
  });
  expect(fetch).toHaveBeenCalledTimes(3);
});

it.each(["delivered", "not_found"])(
  "refreshes once when the run finishes as %s before its next poll",
  async (status) => {
    vi.useFakeTimers();
    const metadata = { capturedAt: "", deliveredAt: "", checksum: "", entries: [] };
    const fetch = vi
      .spyOn(agentMemoryApi, "run")
      .mockResolvedValueOnce({ ...metadata, status: "pending" });
    if (status === "not_found")
      fetch.mockRejectedValue(
        Object.assign(new Error("not_found"), { status: 404 }),
      );
    else fetch.mockResolvedValue({ ...metadata, status });
    const view = renderRun(true);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    view.rerenderRun(false);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
    if (status === "not_found") expect(view.container).toBeEmptyDOMElement();
    else expect(screen.getByText(/Delivered/)).toBeInTheDocument();
    view.rerenderRun(false);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(20_000);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
  },
);

it("does not treat switching to a different inactive run as completion", async () => {
  vi.useFakeTimers();
  const fetch = vi.spyOn(agentMemoryApi, "run").mockResolvedValue({
    status: "pending",
    capturedAt: "",
    deliveredAt: "",
    checksum: "",
    entries: [],
  });
  const view = renderRun(true);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1);
  });
  view.rerenderRun(false, "other-run");
  await act(async () => {
    await vi.advanceTimersByTimeAsync(20_000);
  });
  expect(fetch).toHaveBeenCalledTimes(2);
  expect(fetch).toHaveBeenLastCalledWith("workspace", "other-run");
});

it.each(["pending", "prepared", "delivered"])(
  "revalidates fresh %s memory when a completed run is reopened",
  async (status) => {
    vi.useFakeTimers();
    const metadata = { capturedAt: "", deliveredAt: "", checksum: "", entries: [] };
    const fetch = vi
      .spyOn(agentMemoryApi, "run")
      .mockResolvedValueOnce({ ...metadata, status })
      .mockResolvedValue({ ...metadata, status: "delivered" });
    const first = renderRun(true);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(fetch).toHaveBeenCalledTimes(1);
    first.unmount();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    renderRun(false, first.client);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(screen.getByText(/Delivered/)).toBeInTheDocument();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(20_000);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
  },
);
