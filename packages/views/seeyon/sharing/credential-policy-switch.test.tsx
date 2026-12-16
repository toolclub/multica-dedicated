import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";

// Only the API boundary is faked: the switch, its invalidation and the
// refetch after a successful write run their real code paths against a real
// QueryClient.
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

import { CredentialPolicySwitch } from "./credential-policy-switch";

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

function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return renderWithI18n(
    <NavigationProvider value={navigation}>
      <QueryClientProvider client={client}>
        <CredentialPolicySwitch wsId="ws-1" />
      </QueryClientProvider>
    </NavigationProvider>,
  );
}

/** Stateful fake of the policy endpoint: a PUT changes the stored mode. */
function mockApi(initial: "off" | "required" = "off") {
  let mode = initial;
  requestJSON.mockImplementation((_path, init) => {
    if (init?.method === "PUT") {
      mode = JSON.parse(String(init.body)).mode as "off" | "required";
      return Promise.resolve({ mode });
    }
    return Promise.resolve({ mode });
  });
  return {
    puts: () =>
      requestJSON.mock.calls.filter(([, init]) => init?.method === "PUT"),
  };
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("CredentialPolicySwitch", () => {
  it("turns the confirmation requirement on and back off", async () => {
    const user = userEvent.setup();
    const api = mockApi("off");
    mount();

    const toggle = await screen.findByTestId(
      "credential-sharing-policy-switch",
    );
    await waitFor(() => expect(toggle).toHaveAttribute("aria-checked", "false"));
    expect(toggle).toHaveAccessibleName("Require credential confirmation");
    expect(screen.getByText(/without asking first/)).toBeInTheDocument();
    // W: the consequence for installed legacy clients is visible *before* the
    // admin opts in, not just implied by the 409 behavior.
    expect(
      screen.getByTestId("credential-confirmation-legacy-note"),
    ).toHaveTextContent(
      "Already-installed CLI/desktop clients can't send the confirmation header, so they are refused while this is on. Only shared-agent calls that use your variables are affected.",
    );

    await user.click(toggle);
    await waitFor(() => expect(api.puts()).toHaveLength(1));
    expect(JSON.parse(String(api.puts()[0]?.[1]?.body))).toEqual({
      mode: "required",
    });
    // The persisted value is echoed immediately and the refetch confirms it.
    await waitFor(() => expect(toggle).toHaveAttribute("aria-checked", "true"));
    expect(screen.getByText(/ask before sending/)).toBeInTheDocument();
    // The legacy-client warning stays visible after opting in, too.
    expect(
      screen.getByTestId("credential-confirmation-legacy-note"),
    ).toBeInTheDocument();
    expect(toastSuccess).toHaveBeenCalledWith("Credential confirmation required");

    await user.click(toggle);
    await waitFor(() => expect(api.puts()).toHaveLength(2));
    expect(JSON.parse(String(api.puts()[1]?.[1]?.body))).toEqual({
      mode: "off",
    });
    await waitFor(() =>
      expect(toggle).toHaveAttribute("aria-checked", "false"),
    );
    expect(toastSuccess).toHaveBeenCalledWith(
      "Credential confirmation turned off",
    );
  });

  it("keeps an unknown mode readable as off and reports a failed update", async () => {
    const user = userEvent.setup();
    requestJSON.mockImplementation((_path, init) => {
      if (init?.method === "PUT") return Promise.reject(new Error("boom"));
      // A mode this client predates must not read as an enforced gate.
      return Promise.resolve({ mode: "future_mode" });
    });
    mount();

    const toggle = await screen.findByTestId(
      "credential-sharing-policy-switch",
    );
    await waitFor(() => expect(toggle).toHaveAttribute("aria-checked", "false"));
    await user.click(toggle);
    await waitFor(() => expect(toastError).toHaveBeenCalledWith("boom"));
  });
});
