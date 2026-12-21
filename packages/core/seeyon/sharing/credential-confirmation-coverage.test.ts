// @vitest-environment node
//
// Coverage guard for the client half of spec CB-4: every server endpoint that
// can answer `409 credential_sharing_confirmation_required` must have its
// ApiClient method routed through `withCredentialSharingConfirmation`, or the
// UI receives a refusal it cannot turn into a confirmation prompt.
//
// The endpoint table lives next to the wrapper (`CREDENTIAL_CONFIRMATION_GATED_ENDPOINTS`).
// This test parses `api/client.ts` (TypeScript AST, no network) and asserts the
// set of wrapped methods is EXACTLY that table — adding either a server gate or
// a stray wrapper breaks it.
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import { describe, expect, it } from "vitest";

import {
  CREDENTIAL_CONFIRMATION_GATED_ENDPOINTS,
  CREDENTIAL_CONFIRMATION_GATED_METHODS,
} from "./credential-confirmation";

const clientSource = ts.createSourceFile(
  "client.ts",
  readFileSync(fileURLToPath(new URL("../../api/client.ts", import.meta.url)), "utf8"),
  ts.ScriptTarget.Latest,
  true,
);

function isCredentialConfirmationCall(node: ts.Node): boolean {
  if (!ts.isCallExpression(node)) return false;
  const callee = node.expression;
  return ts.isIdentifier(callee) && callee.text === "withCredentialSharingConfirmation";
}

function wrappedClientMethods(): Set<string> {
  const wrapped = new Set<string>();
  for (const statement of clientSource.statements) {
    if (!ts.isClassDeclaration(statement)) continue;
    for (const member of statement.members) {
      if (!ts.isMethodDeclaration(member) || !member.body) continue;
      let found = false;
      const visit = (node: ts.Node): void => {
        if (found) return;
        if (isCredentialConfirmationCall(node)) {
          found = true;
          return;
        }
        ts.forEachChild(node, visit);
      };
      visit(member.body);
      if (found && ts.isIdentifier(member.name)) {
        wrapped.add(member.name.text);
      }
    }
  }
  return wrapped;
}

describe("credential-sharing confirmation client coverage", () => {
  it("declares every gated endpoint exactly once", () => {
    const methods = CREDENTIAL_CONFIRMATION_GATED_ENDPOINTS.map((endpoint) => endpoint.client);
    expect(new Set(methods).size).toBe(methods.length);
    const endpoints = CREDENTIAL_CONFIRMATION_GATED_ENDPOINTS.map(
      (endpoint) => `${endpoint.method} ${endpoint.path}`,
    );
    expect(new Set(endpoints).size).toBe(endpoints.length);
  });

  it("keeps the exported method list derived from the endpoint table", () => {
    expect(CREDENTIAL_CONFIRMATION_GATED_METHODS).toEqual(
      CREDENTIAL_CONFIRMATION_GATED_ENDPOINTS.map((endpoint) => endpoint.client),
    );
  });

  it("wraps exactly the gated client methods with the confirmation flow", () => {
    const wrapped = wrappedClientMethods();
    expect([...wrapped].sort()).toEqual(
      [...CREDENTIAL_CONFIRMATION_GATED_METHODS].sort(),
    );
  });

  it("names the server's 409 surface in the table (regression snapshot)", () => {
    // Deliberately duplicated here: if a server gate is added, this test and the
    // table must both change, which is the reviewable moment the guard exists
    // for. Keep the list sorted by path for a readable diff.
    expect(CREDENTIAL_CONFIRMATION_GATED_ENDPOINTS.map((endpoint) => `${endpoint.method} ${endpoint.path}`).sort())
      .toEqual([
        "POST /api/chat/sessions/{sessionId}/messages",
        "POST /api/comments/{commentId}/question-answer",
        "POST /api/comments/{commentId}/sub-issues",
        "POST /api/docs/{docId}/comments",
        "POST /api/issues",
        "POST /api/issues/batch-update",
        "POST /api/issues/quick-create",
        "POST /api/issues/{id}/comments",
        "POST /api/issues/{id}/quick-actions/{quickActionId}/run",
        "POST /api/issues/{id}/rerun",
        "PUT /api/comments/{commentId}",
        "PUT /api/issues/{id}",
      ]);
  });
});
