// Cross-workspace credential sharing: the initiator's acknowledgement flow.
//
// A shared agent runs on the PUBLISHER's machine while resolving the invoker's
// personal variables, so the initiator's values leave their workspace. The
// server refuses an interactive invocation that did not explicitly confirm it
// (409 `credential_sharing_confirmation_required` + the variable NAMES, never
// values). This module owns the client half: identify that refusal, ask the
// user through a dialog mounted by `CredentialConfirmationDialog`, then retry
// the same request once with the confirmation header.
//
// by AI.Coding
import { create } from "zustand";

/** Must match `sharing.ConfirmationHeader` on the server. */
export const CREDENTIAL_CONFIRMATION_HEADER = "X-Confirm-Credential-Sharing";
/** Must match `credentialSharingConfirmationCode` on the server. */
export const CREDENTIAL_CONFIRMATION_CODE = "credential_sharing_confirmation_required";

/**
 * Every server endpoint that can answer `409 credential_sharing_confirmation_required`
 * (workspace policy `required`), with the ApiClient method that calls it.
 *
 * The server emits this refusal from its credential-assembly seam plus a few
 * write-before-enqueue preflights (issue create/assign/batch, comment
 * create/edit, question answer, doc discussion, quick action, quick create,
 * context sub-issue, rerun and chat).
 * A new server gate without a wrapped client method makes the feature
 * unusable for the people it targets — the UI would receive a 409 it cannot
 * turn into a confirmation prompt. `credential-confirmation-coverage.test.ts`
 * asserts this list and the wrappers in `api/client.ts` stay in sync.
 */
export const CREDENTIAL_CONFIRMATION_GATED_ENDPOINTS = [
  { method: "POST", path: "/api/chat/sessions/{sessionId}/messages", client: "sendChatMessage" },
  { method: "POST", path: "/api/docs/{docId}/comments", client: "createDocComment" },
  { method: "POST", path: "/api/issues/{id}/comments", client: "createComment" },
  { method: "PUT", path: "/api/comments/{commentId}", client: "updateComment" },
  { method: "POST", path: "/api/issues/quick-create", client: "quickCreateIssue" },
  { method: "POST", path: "/api/comments/{commentId}/question-answer", client: "answerCommentQuestion" },
  { method: "POST", path: "/api/comments/{commentId}/sub-issues", client: "createCommentSubIssue" },
  { method: "POST", path: "/api/issues", client: "createIssue" },
  { method: "PUT", path: "/api/issues/{id}", client: "updateIssue" },
  { method: "POST", path: "/api/issues/batch-update", client: "batchUpdateIssues" },
  { method: "POST", path: "/api/issues/{id}/rerun", client: "rerunIssue" },
  { method: "POST", path: "/api/issues/{id}/quick-actions/{quickActionId}/run", client: "runQuickAction" },
] as const;

/** Client methods that must route through `withCredentialSharingConfirmation`. */
export const CREDENTIAL_CONFIRMATION_GATED_METHODS = CREDENTIAL_CONFIRMATION_GATED_ENDPOINTS.map(
  (endpoint) => endpoint.client,
);

interface PendingCredentialConfirmation {
  names: string[];
  resolve: (confirmed: boolean) => void;
}

interface CredentialConfirmationState {
  pending: PendingCredentialConfirmation | null;
  /** Requests refused while a dialog was already open, oldest first. */
  queue: PendingCredentialConfirmation[];
  request: (names: string[]) => Promise<boolean>;
  settle: (confirmed: boolean) => void;
}

/**
 * Pending confirmations live in a store so the headless API layer can ask for
 * one and a mounted React dialog can answer it.
 *
 * Requests are QUEUED, never overwritten: two concurrent 409s (e.g. a chat send
 * and a comment post in flight together) each own a promise, and replacing the
 * slot would leave the first one unresolved forever. The dialog shows one at a
 * time and advances as each is answered.
 */
const store = create<CredentialConfirmationState>((set, get) => ({
  pending: null,
  queue: [],
  request: (names) =>
    new Promise<boolean>((resolve) => {
      const entry = { names: [...names], resolve };
      set((state) =>
        state.pending
          ? { queue: [...state.queue, entry] }
          : { pending: entry },
      );
    }),
  settle: (confirmed) => {
    const state = get();
    const pending = state.pending;
    if (!pending) return;
    pending.resolve(confirmed);
    const [next, ...rest] = state.queue;
    set({ pending: next ?? null, queue: rest });
  },
}));

/** The confirmation waiting for an answer, if any (headless read). */
export function pendingCredentialConfirmation(): PendingCredentialConfirmation | null {
  return store.getState().pending;
}

/** The dialog's subscription to the pending confirmation. */
export function usePendingCredentialConfirmation(): PendingCredentialConfirmation | null {
  return store((state) => state.pending);
}

/** Asks the mounted dialog for an answer and waits for it. */
export function requestCredentialConfirmation(names: string[]): Promise<boolean> {
  return store.getState().request(names);
}

/** Answers the pending confirmation (the dialog's two buttons). */
export function settleCredentialConfirmation(confirmed: boolean): void {
  store.getState().settle(confirmed);
}

/**
 * Returns the variable names of a credential-sharing refusal, or null when the
 * error is something else. Structural on purpose: importing `ApiError` here
 * would make the API client (which calls this) and this module import each
 * other.
 */
export function credentialConfirmationNames(error: unknown): string[] | null {
  if (typeof error !== "object" || error === null) return null;
  const status = (error as { status?: unknown }).status;
  const body = (error as { body?: unknown }).body;
  if (status !== 409 || typeof body !== "object" || body === null) return null;
  const { code, names } = body as { code?: unknown; names?: unknown };
  if (code !== CREDENTIAL_CONFIRMATION_CODE) return null;
  if (!Array.isArray(names)) return [];
  return names.filter((name): name is string => typeof name === "string");
}

/** Request header value for a confirmed attempt; undefined otherwise. */
export function credentialConfirmationHeaders(
  confirmed: boolean | undefined,
): Record<string, string> | undefined {
  return confirmed ? { [CREDENTIAL_CONFIRMATION_HEADER]: "1" } : undefined;
}

export function withCredentialSharingConfirmation<T>(
  run: (confirmed: boolean) => Promise<T>,
): Promise<T>;
export async function withCredentialSharingConfirmation(
  run: (confirmed: boolean) => Promise<unknown>,
): Promise<unknown> {
  // Runs an interactive request unconfirmed first; on the structured refusal
  // asks the user and retries exactly once with the confirmation header. Any
  // other error, or a dismissed dialog, propagates unchanged so the caller's
  // existing failure handling still owns it.
  try {
    return await run(false);
  } catch (error) {
    const names = credentialConfirmationNames(error);
    if (names === null) throw error;
    const confirmed = await requestCredentialConfirmation(names);
    if (!confirmed) throw error;
    return run(true);
  }
}
