import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";

// Only the API boundary is faked: the switch, the preflight dialog, the
// confirmed re-send and the invalidation all run their real code paths against
// a real QueryClient.
const requestJSON = vi.hoisted(() =>
  vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>(),
);
const toastError = vi.hoisted(() => vi.fn());
const toastSuccess = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/api")>(
      "@multica/core/api",
    );
  return { ...actual, api: { requestJSON } };
});
vi.mock("sonner", () => ({
  toast: { success: toastSuccess, error: toastError },
}));

import { PolicySwitch } from "./policy-switch";

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/settings",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => `https://multica.example${path}`,
  openInNewTab: vi.fn(),
};

// Providers are nested inside the render tree: `renderWithI18n`'s own wrapper
// must stay outermost, or passing a `wrapper` option would replace the i18n
// provider and every label would come back empty.
function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return renderWithI18n(
    <NavigationProvider value={navigation}>
      <QueryClientProvider client={client}>
        <PolicySwitch wsId="ws-1" />
      </QueryClientProvider>
    </NavigationProvider>,
  );
}

const AFFECTED = {
  policy: "allow",
  applied: false,
  affected_agents: [
    {
      agent_id: "agent-1",
      name: "ops-platform",
      source_workspace_name: "zhongduanceshibu",
    },
  ],
  affected_automations: [
    { kind: "autopilot", id: "auto-1", name: "Nightly patrol" },
  ],
};

/**
 * Stateful fake of the two policy endpoints: the preflight answer writes
 * nothing, the confirmed call flips the stored policy, and the GET reflects
 * it — which is what makes the post-invalidation render meaningful.
 */
function mockPolicyApi(options: { affected?: unknown[] } = {}) {
  const affected = options.affected ?? AFFECTED.affected_agents;
  let policy = "allow";
  requestJSON.mockImplementation((_path, init) => {
    if (init?.method === "PUT") {
      const body = JSON.parse(String(init.body)) as {
        policy: "allow" | "deny";
        confirm?: boolean;
      };
      if (body.policy === "deny" && affected.length > 0 && !body.confirm) {
        return Promise.resolve({
          policy: "allow",
          applied: false,
          affected_agents: affected,
          affected_automations: AFFECTED.affected_automations,
        });
      }
      policy = body.policy;
      return Promise.resolve({
        policy,
        applied: true,
        affected_agents: [],
        affected_automations: [],
      });
    }
    return Promise.resolve({ policy });
  });
  return {
    puts: () =>
      requestJSON.mock.calls.filter(([, init]) => init?.method === "PUT"),
  };
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("PolicySwitch", () => {
  it("shows the preflight list before blocking and only writes on confirm", async () => {
    const user = userEvent.setup();
    const api = mockPolicyApi();
    mount();

    const toggle = await screen.findByTestId("foreign-agent-policy-switch");
    await waitFor(() => expect(toggle).toHaveAttribute("aria-checked", "true"));
    await user.click(toggle);

    // First call: unconfirmed, so nothing was applied and the preflight list
    // names what the switch would stop.
    const list = await screen.findByTestId("policy-preflight-list");
    expect(list).toHaveTextContent("ops-platform");
    expect(list).toHaveTextContent("zhongduanceshibu");
    expect(list).toHaveTextContent("Nightly patrol");
    expect(list).toHaveTextContent("autopilot");
    expect(api.puts()).toHaveLength(1);
    expect(JSON.parse(String(api.puts()[0]?.[1]?.body))).toEqual({
      policy: "deny",
    });

    await user.click(screen.getByRole("button", { name: "Block them" }));
    await waitFor(() => expect(api.puts()).toHaveLength(2));
    expect(JSON.parse(String(api.puts()[1]?.[1]?.body))).toEqual({
      policy: "deny",
      confirm: true,
    });
    // Applied: the dialog is gone and the workspace reads as blocked.
    await waitFor(() =>
      expect(
        screen.queryByTestId("policy-preflight-list"),
      ).not.toBeInTheDocument(),
    );
    expect(await screen.findByText(/blocked in this workspace/)).toBeInTheDocument();
    expect(toastSuccess).toHaveBeenCalledWith("Foreign agents blocked");
  });

  it("applies directly when nothing is affected and can be turned back on", async () => {
    const user = userEvent.setup();
    const api = mockPolicyApi({ affected: [] });
    mount();

    const toggle = await screen.findByTestId("foreign-agent-policy-switch");
    await waitFor(() => expect(toggle).toHaveAttribute("aria-checked", "true"));
    await user.click(toggle);
    await waitFor(() => expect(api.puts()).toHaveLength(1));
    expect(screen.queryByTestId("policy-preflight-list")).not.toBeInTheDocument();
    expect(JSON.parse(String(api.puts()[0]?.[1]?.body))).toEqual({
      policy: "deny",
    });

    // Back to allow: the safe direction never asks for confirmation.
    await waitFor(() => expect(toggle).toHaveAttribute("aria-checked", "false"));
    await user.click(toggle);
    await waitFor(() => expect(api.puts()).toHaveLength(2));
    expect(JSON.parse(String(api.puts()[1]?.[1]?.body))).toEqual({
      policy: "allow",
    });
    expect(await screen.findByText(/Turning this off stops/)).toBeInTheDocument();
  });

  it("keeps an unknown policy readable as allow and reports a failed update", async () => {
    const user = userEvent.setup();
    requestJSON.mockImplementation((_path, init) => {
      if (init?.method === "PUT") return Promise.reject(new Error("boom"));
      // A policy value this client predates must not read as a hard stop.
      return Promise.resolve({ policy: "instance_override" });
    });
    mount();

    const toggle = await screen.findByTestId("foreign-agent-policy-switch");
    await waitFor(() => expect(toggle).toHaveAttribute("aria-checked", "true"));
    await user.click(toggle);
    await waitFor(() => expect(toastError).toHaveBeenCalledWith("boom"));
  });
});
