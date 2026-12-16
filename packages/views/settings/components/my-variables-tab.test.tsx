// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { VariableInfo } from "@multica/core/api/schemas";
import { getTestResources } from "../../test/i18n";

const listMock = vi.hoisted(() => vi.fn());
const setMock = vi.hoisted(() => vi.fn());
const revokeMock = vi.hoisted(() => vi.fn());
const revealMock = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", () => ({
  api: {
    listVariables: (...args: unknown[]) => listMock(...args),
    setVariable: (...args: unknown[]) => setMock(...args),
    revokeVariable: (...args: unknown[]) => revokeMock(...args),
    revealVariable: (...args: unknown[]) => revealMock(...args),
  },
}));

const toastMock = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
  info: vi.fn(),
}));
vi.mock("sonner", () => ({ toast: toastMock }));

import { MyVariablesTab } from "./my-variables-tab";

function variable(overrides: Partial<VariableInfo> = {}): VariableInfo {
  return {
    name: "GITLAB_TOKEN",
    hint: "…abcd",
    status: "active",
    expires_at: null,
    last_used_at: null,
    ...overrides,
  };
}

function TestShell({ children }: { children: React.ReactNode }) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return (
    <I18nProvider locale="en" resources={getTestResources()}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </I18nProvider>
  );
}

function renderTab() {
  return render(
    <TestShell>
      <MyVariablesTab />
    </TestShell>,
  );
}

describe("MyVariablesTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    listMock.mockResolvedValue([variable()]);
    setMock.mockResolvedValue(variable());
    revokeMock.mockResolvedValue(undefined);
    revealMock.mockResolvedValue({ name: "GITLAB_TOKEN", value: "secret-revealed-9" });
  });

  afterEach(cleanup);

  it("lists the member's variables and marks an elapsed one expired", async () => {
    listMock.mockResolvedValue([
      variable(),
      variable({ name: "OLD_TOKEN", status: "expired", expires_at: "2000-01-01T00:00:00Z" }),
    ]);

    renderTab();

    expect(await screen.findByText("GITLAB_TOKEN")).toBeInTheDocument();
    expect(screen.getByText("OLD_TOKEN")).toBeInTheDocument();
    expect(screen.getByText("expired")).toBeInTheDocument();
    expect(screen.getByText("active")).toBeInTheDocument();
  });

  it("saves a variable with an uppercased name and coercion of the expiry date", async () => {
    renderTab();
    await screen.findByText("GITLAB_TOKEN");

    const name = screen.getByLabelText("Name");
    await userEvent.type(name, "gitlab_token");
    expect(name).toHaveValue("GITLAB_TOKEN");

    await userEvent.type(screen.getByLabelText("Value"), "secret-value");
    fireEvent.change(screen.getByLabelText("Expires on (optional)"), {
      target: { value: "2026-12-31" },
    });

    await userEvent.click(screen.getByRole("button", { name: "Save variable" }));

    await waitFor(() => expect(setMock).toHaveBeenCalledTimes(1));
    expect(setMock).toHaveBeenCalledWith({
      name: "GITLAB_TOKEN",
      value: "secret-value",
      expires_at: new Date("2026-12-31T00:00:00Z").toISOString(),
    });
    expect(toastMock.success).toHaveBeenCalled();
  });

  it("keeps a non-uppercase name from being saved", async () => {
    renderTab();
    await screen.findByText("GITLAB_TOKEN");

    // A name that violates [A-Z_][A-Z0-9_]* after uppercasing is still invalid.
    await userEvent.type(screen.getByLabelText("Name"), "1BAD");
    await userEvent.type(screen.getByLabelText("Value"), "x");

    expect(
      screen.getByRole("button", { name: "Save variable" }),
    ).toBeDisabled();
    expect(setMock).not.toHaveBeenCalled();
  });

  it("revokes only after confirmation", async () => {
    renderTab();
    await screen.findByText("GITLAB_TOKEN");

    await userEvent.click(
      screen.getByRole("button", { name: "Revoke variable GITLAB_TOKEN" }),
    );
    await userEvent.click(await screen.findByRole("button", { name: "Revoke" }));

    await waitFor(() =>
      expect(revokeMock).toHaveBeenCalledWith("GITLAB_TOKEN"),
    );
  });

  it("reveals the value only after the eye is clicked, and hides it again", async () => {
    renderTab();
    await screen.findByText("GITLAB_TOKEN");

    // Nothing revealed yet.
    expect(screen.queryByText("secret-revealed-9")).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Show value of GITLAB_TOKEN" }));
    await waitFor(() => expect(revealMock).toHaveBeenCalledWith("GITLAB_TOKEN"));
    expect(await screen.findByText("secret-revealed-9")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Hide value" }));
    expect(screen.queryByText("secret-revealed-9")).not.toBeInTheDocument();
  });
});
