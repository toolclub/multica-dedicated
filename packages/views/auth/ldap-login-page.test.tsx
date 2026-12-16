import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import { configStore } from "@multica/core/config";
import enAuth from "../locales/en/auth.json";
import enCommon from "../locales/en/common.json";

const mocks = vi.hoisted(() => ({
  login: vi.fn(),
  config: vi.fn(),
  workspaces: vi.fn(),
  seed: vi.fn(),
  cli: vi.fn(),
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: { getState: () => ({ loginWithLDAP: mocks.login }) },
}));
vi.mock("@multica/core/api", () => ({
  api: { getConfig: mocks.config, listWorkspaces: mocks.workspaces, issueCliToken: mocks.cli },
}));
vi.mock("@tanstack/react-query", async () => ({
  ...(await vi.importActual("@tanstack/react-query")),
  useQueryClient: () => ({ setQueryData: mocks.seed }),
}));

import { LDAPLoginPage } from "./ldap-login-page";
import { LoginPage } from "./login-page";

describe("LDAP login wiring", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    configStore.getState().setAuthConfig({
      authProvider: "ldap",
      invitationDelivery: "in_app",
      allowSignup: true,
    });
    mocks.workspaces.mockResolvedValue([]);
  });

  it("shows only LDAP and clears the password after a successful login", async () => {
    mocks.login.mockResolvedValue({ id: "employee" });
    const success = vi.fn();
    render(
      <I18nProvider
        locale="en"
        resources={{ en: { auth: enAuth, common: enCommon } }}
      >
        <LoginPage
          onSuccess={success}
          google={{ clientId: "legacy", redirectUri: "/callback" }}
        />
      </I18nProvider>,
    );
    expect(
      screen.queryByRole("button", { name: /google/i }),
    ).not.toBeInTheDocument();
    await userEvent.type(screen.getByLabelText(/employee account/i), "alice");
    const password = screen.getByLabelText(/password/i);
    await userEvent.type(password, "transient-test-password");
    await userEvent.click(screen.getByRole("button", { name: /^sign in$/i }));
    await waitFor(() => expect(success).toHaveBeenCalledOnce());
    expect(mocks.login).toHaveBeenCalledWith(
      "alice",
      "transient-test-password",
    );
    expect(mocks.seed).toHaveBeenCalled();
    expect(password).toHaveValue("");
  });

  it("clears rejected passwords and shows a generic error", async () => {
    mocks.login.mockRejectedValue(new Error("private directory detail"));
    const success = vi.fn();
    render(
      <I18nProvider
        locale="en"
        resources={{ en: { auth: enAuth, common: enCommon } }}
      >
        <LoginPage onSuccess={success} />
      </I18nProvider>,
    );
    await userEvent.type(screen.getByLabelText(/employee account/i), "alice");
    const password = screen.getByLabelText(/password/i);
    await userEvent.type(password, "wrong-password");
    await userEvent.click(screen.getByRole("button", { name: /^sign in$/i }));
    await screen.findByRole("alert");
    expect(password).toHaveValue("");
    expect(
      screen.queryByText("private directory detail"),
    ).not.toBeInTheDocument();
    expect(success).not.toHaveBeenCalled();
  });
});


describe("managed LDAP form", () => {
  it.each(["native", undefined])("does not submit passwords when the server advertises %s", async (provider) => {
    mocks.login.mockClear();
    mocks.config.mockResolvedValue({ auth_provider: provider });
    render(<I18nProvider locale="en" resources={{ en: { auth: enAuth, common: enCommon } }}>
      <LDAPLoginPage onSuccess={vi.fn()} requireLDAPServer />
    </I18nProvider>);
    await userEvent.type(screen.getByLabelText(/employee account/i), "alice");
    await userEvent.type(screen.getByLabelText(/password/i), "temporary");
    await userEvent.click(screen.getByRole("button", { name: /^sign in$/i }));
    await screen.findByRole("alert");
    expect(mocks.login).not.toHaveBeenCalled();
    expect(screen.getByLabelText(/password/i)).toHaveValue("");
    expect(screen.queryByRole("button", { name: /google|email/i })).not.toBeInTheDocument();
  });
});
