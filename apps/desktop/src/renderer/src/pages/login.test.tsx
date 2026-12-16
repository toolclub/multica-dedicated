import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

const ldap = vi.hoisted(() => vi.fn());
vi.mock("@multica/views/auth", () => ({
  LDAPLoginPage: (props: { disabled: boolean; requireLDAPServer: boolean }) => {
    ldap(props);
    return <div>Account and password</div>;
  },
  LoginPage: () => { throw new Error("Desktop must never render the email login selector"); },
}));
vi.mock("@multica/views/i18n", () => ({ useT: () => ({ t: () => "Set your server" }) }));
vi.mock("../components/server-settings", () => ({ ServerSettingsButton: () => <button>Server settings</button> }));
vi.mock("@multica/views/platform", () => ({ DragStrip: () => null }));
import { DesktopLoginPage } from "./login";

// Shared LDAP form behavior lives in packages/views/auth/ldap-login-page.test.tsx.
// This suite locks the platform decision, independent of runtime auth provider.
describe("managed desktop login", () => {
  it.each([false, true])("always selects password sign-in (setup=%s)", (disabled) => {
    render(<DesktopLoginPage disabled={disabled} />);
    expect(screen.getByText("Account and password")).toBeInTheDocument();
    expect(ldap).toHaveBeenLastCalledWith(expect.objectContaining({ disabled, requireLDAPServer: true }));
  });
});
