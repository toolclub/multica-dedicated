// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  CREDENTIAL_CONFIRMATION_CODE,
  CREDENTIAL_CONFIRMATION_HEADER,
  credentialConfirmationHeaders,
  credentialConfirmationNames,
  pendingCredentialConfirmation,
  requestCredentialConfirmation,
  settleCredentialConfirmation,
  withCredentialSharingConfirmation,
} from "./credential-confirmation";

function refusal(names: string[]) {
  return Object.assign(new Error("confirmation required"), {
    status: 409,
    body: { code: CREDENTIAL_CONFIRMATION_CODE, names },
  });
}

describe("credentialConfirmationNames", () => {
  it("extracts the names from the structured 409", () => {
    expect(credentialConfirmationNames(refusal(["A", "B"]))).toEqual(["A", "B"]);
  });

  it("returns an empty list when the server named no variables", () => {
    expect(credentialConfirmationNames(refusal([]))).toEqual([]);
  });

  it("ignores other failures", () => {
    expect(credentialConfirmationNames(new Error("boom"))).toBeNull();
    expect(credentialConfirmationNames({ status: 409, body: { code: "x" } })).toBeNull();
    expect(
      credentialConfirmationNames({ status: 500, body: { code: CREDENTIAL_CONFIRMATION_CODE } }),
    ).toBeNull();
    expect(credentialConfirmationNames(null)).toBeNull();
  });
});

describe("credentialConfirmationHeaders", () => {
  it("sets the contract header only on a confirmed attempt", () => {
    expect(credentialConfirmationHeaders(true)).toEqual({
      [CREDENTIAL_CONFIRMATION_HEADER]: "1",
    });
    expect(credentialConfirmationHeaders(false)).toBeUndefined();
    expect(credentialConfirmationHeaders(undefined)).toBeUndefined();
  });
});

describe("withCredentialSharingConfirmation", () => {
  beforeEach(() => {
    settleCredentialConfirmation(false);
  });

  it("exposes the ask/settle pair the dialog binds to", async () => {
    const answer = requestCredentialConfirmation(["A"]);
    expect(pendingCredentialConfirmation()?.names).toEqual(["A"]);
    settleCredentialConfirmation(true);
    await expect(answer).resolves.toBe(true);
    expect(pendingCredentialConfirmation()).toBeNull();
  });

  it("queues concurrent refusals instead of overwriting the first", async () => {
    const first = requestCredentialConfirmation(["A"]);
    const second = requestCredentialConfirmation(["B"]);
    expect(pendingCredentialConfirmation()?.names).toEqual(["A"]);

    settleCredentialConfirmation(true);
    await expect(first).resolves.toBe(true);
    // The second request is still alive and becomes the visible dialog.
    expect(pendingCredentialConfirmation()?.names).toEqual(["B"]);
    settleCredentialConfirmation(false);
    await expect(second).resolves.toBe(false);
    expect(pendingCredentialConfirmation()).toBeNull();
  });

  it("passes a first-try success straight through without asking", async () => {
    const run = vi.fn().mockResolvedValue("ok");
    await expect(withCredentialSharingConfirmation(run)).resolves.toBe("ok");
    expect(run).toHaveBeenCalledTimes(1);
    expect(run).toHaveBeenCalledWith(false);
    expect(pendingCredentialConfirmation()).toBeNull();
  });

  it("asks, then retries once with the confirmation flag", async () => {
    const run = vi
      .fn()
      .mockImplementationOnce(() => Promise.reject(refusal(["A", "B"])))
      .mockResolvedValueOnce("sent");

    const pending = withCredentialSharingConfirmation(run);
    // The dialog is mounted elsewhere; settling the store is what a click does.
    await vi.waitFor(() => {
      expect(pendingCredentialConfirmation()).not.toBeNull();
    });
    const requested = pendingCredentialConfirmation();
    expect(requested?.names).toEqual(["A", "B"]);
    settleCredentialConfirmation(true);

    await expect(pending).resolves.toBe("sent");
    expect(run).toHaveBeenCalledTimes(2);
    expect(run).toHaveBeenNthCalledWith(2, true);
    expect(pendingCredentialConfirmation()).toBeNull();
  });

  it("rethrows the original refusal when the user cancels", async () => {
    const failure = refusal(["A"]);
    const run = vi.fn().mockRejectedValueOnce(failure);

    const pending = withCredentialSharingConfirmation(run);
    await vi.waitFor(() => {
      expect(pendingCredentialConfirmation()).not.toBeNull();
    });
    settleCredentialConfirmation(false);

    await expect(pending).rejects.toBe(failure);
    expect(run).toHaveBeenCalledTimes(1);
  });

  it("does not retry non-confirmation failures", async () => {
    const failure = Object.assign(new Error("forbidden"), { status: 403 });
    const run = vi.fn().mockRejectedValueOnce(failure);
    await expect(withCredentialSharingConfirmation(run)).rejects.toBe(failure);
    expect(run).toHaveBeenCalledTimes(1);
    expect(pendingCredentialConfirmation()).toBeNull();
  });
});
