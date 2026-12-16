import { beforeEach, describe, expect, it } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  requestCredentialConfirmation,
  settleCredentialConfirmation,
} from "@multica/core/seeyon/sharing";
import { renderWithI18n } from "../../test/i18n";

import { CredentialConfirmationDialog } from "./credential-confirmation-dialog";

describe("CredentialConfirmationDialog", () => {
  beforeEach(() => {
    settleCredentialConfirmation(false);
  });

  it("renders nothing while no confirmation is pending", () => {
    renderWithI18n(<CredentialConfirmationDialog />);
    expect(screen.queryByTestId("credential-confirmation-dialog")).toBeNull();
  });

  it("explains the destination and lists the variable names (not values)", async () => {
    renderWithI18n(<CredentialConfirmationDialog />);
    let decision!: Promise<boolean>;
    act(() => {
      decision = requestCredentialConfirmation(["SHARE_TOKEN", "OTHER"]);
    });

    expect(await screen.findByTestId("credential-confirmation-dialog")).toBeTruthy();
    expect(screen.getByText(/publisher's machine/i)).toBeTruthy();
    const names = screen.getByTestId("credential-confirmation-names");
    expect(names.textContent).toContain("SHARE_TOKEN");
    expect(names.textContent).toContain("OTHER");

    act(() => settleCredentialConfirmation(false));
    await expect(decision).resolves.toBe(false);
  });

  it("settles true when the initiator confirms", async () => {
    const user = userEvent.setup();
    renderWithI18n(<CredentialConfirmationDialog />);
    let decision!: Promise<boolean>;
    act(() => {
      decision = requestCredentialConfirmation(["SHARE_TOKEN"]);
    });

    const confirm = await screen.findByTestId("credential-confirmation-confirm");
    await user.click(confirm);

    await expect(decision).resolves.toBe(true);
    await waitFor(() => {
      expect(screen.queryByTestId("credential-confirmation-dialog")).toBeNull();
    });
  });

  it("settles false when the initiator cancels", async () => {
    const user = userEvent.setup();
    renderWithI18n(<CredentialConfirmationDialog />);
    let decision!: Promise<boolean>;
    act(() => {
      decision = requestCredentialConfirmation(["SHARE_TOKEN"]);
    });

    const cancel = await screen.findByTestId("credential-confirmation-cancel");
    await user.click(cancel);

    await expect(decision).resolves.toBe(false);
  });
});
