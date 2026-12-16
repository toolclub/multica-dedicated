// Interaction coverage for the two entries the first review found ungated on
// the client: editing a comment (which can add an @mention) and running a quick
// action (whose prompt can name a shared agent). With the workspace policy
// `required`, the server answers 409; the dialog must appear, confirm must
// retry ONCE with the confirmation header, and cancel must leave the data
// untouched (exactly one request, no write retry).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiClient, ApiError } from "@multica/core/api";
import { EMPTY_COMMENT } from "@multica/core/api/schemas";
import {
  CREDENTIAL_CONFIRMATION_HEADER,
  pendingCredentialConfirmation,
  settleCredentialConfirmation,
} from "@multica/core/seeyon/sharing";
import { renderWithI18n } from "../../test/i18n";

import { CredentialConfirmationDialog } from "./credential-confirmation-dialog";

const REFUSAL = {
  code: "credential_sharing_confirmation_required",
  error: "confirm",
  names: ["SHARE_TOKEN"],
};

function jsonResponse(status: number, body: unknown) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function refusalResponse() {
  return jsonResponse(409, REFUSAL);
}

function headersOf(call: readonly unknown[] | undefined): Record<string, string> {
  const init = call?.[1] as RequestInit | undefined;
  return (init?.headers as Record<string, string> | undefined) ?? {};
}

describe("credential-sharing confirmation interaction", () => {
  beforeEach(() => {
    settleCredentialConfirmation(false);
    vi.stubGlobal("fetch", vi.fn());
  });

  afterEach(() => {
    settleCredentialConfirmation(false);
    vi.unstubAllGlobals();
  });

  it("updateComment: confirm → dialog → retries once with the header", async () => {
    const user = userEvent.setup();
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(refusalResponse())
      .mockResolvedValueOnce(jsonResponse(200, { id: "comment-1", content: "edited" }));
    vi.stubGlobal("fetch", fetchMock);

    renderWithI18n(<CredentialConfirmationDialog />);
    const client = new ApiClient("https://api.example.test");
    const pending = client.updateComment("comment-1", "edited with @agent");

    const confirm = await screen.findByTestId("credential-confirmation-confirm");
    expect(pendingCredentialConfirmation()?.names).toEqual(["SHARE_TOKEN"]);
    await user.click(confirm);

    await expect(pending).resolves.toMatchObject({ id: "comment-1" });
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(headersOf(fetchMock.mock.calls[0])?.[CREDENTIAL_CONFIRMATION_HEADER]).toBeUndefined();
    expect(headersOf(fetchMock.mock.calls[1])?.[CREDENTIAL_CONFIRMATION_HEADER]).toBe("1");
    await waitFor(() => {
      expect(screen.queryByTestId("credential-confirmation-dialog")).toBeNull();
    });
  });

  it("updateComment: cancel → no retry, the edit is not written", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn().mockResolvedValueOnce(refusalResponse());
    vi.stubGlobal("fetch", fetchMock);

    renderWithI18n(<CredentialConfirmationDialog />);
    const client = new ApiClient("https://api.example.test");
    const outcome = client.updateComment("comment-1", "edited").then(
      (value) => ({ value }),
      (error: unknown) => ({ error }),
    );

    const cancel = await screen.findByTestId("credential-confirmation-cancel");
    await user.click(cancel);

    const settled = await outcome;
    expect(settled).toHaveProperty("error");
    expect((settled as { error: unknown }).error).toBeInstanceOf(ApiError);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(headersOf(fetchMock.mock.calls[0])?.[CREDENTIAL_CONFIRMATION_HEADER]).toBeUndefined();
  });

  it("runQuickAction: confirm → dialog → retries once with the header", async () => {
    const user = userEvent.setup();
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(refusalResponse())
      .mockResolvedValueOnce(jsonResponse(201, EMPTY_COMMENT));
    vi.stubGlobal("fetch", fetchMock);

    renderWithI18n(<CredentialConfirmationDialog />);
    const client = new ApiClient("https://api.example.test");
    const pending = client.runQuickAction("issue-1", "action-1");

    const confirm = await screen.findByTestId("credential-confirmation-confirm");
    expect(pendingCredentialConfirmation()?.names).toEqual(["SHARE_TOKEN"]);
    await user.click(confirm);

    await expect(pending).resolves.toMatchObject({ id: "" });
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(String(fetchMock.mock.calls[0 as never]?.[0])).toContain(
      "/api/issues/issue-1/quick-actions/action-1/run",
    );
    expect(headersOf(fetchMock.mock.calls[1])?.[CREDENTIAL_CONFIRMATION_HEADER]).toBe("1");
  });

  it("runQuickAction: cancel → no retry, no comment is posted", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn().mockResolvedValueOnce(refusalResponse());
    vi.stubGlobal("fetch", fetchMock);

    renderWithI18n(<CredentialConfirmationDialog />);
    const client = new ApiClient("https://api.example.test");
    const outcome = client.runQuickAction("issue-1", "action-1").then(
      (value) => ({ value }),
      (error: unknown) => ({ error }),
    );

    const cancel = await screen.findByTestId("credential-confirmation-cancel");
    await user.click(cancel);

    const settled = await outcome;
    expect(settled).toHaveProperty("error");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
