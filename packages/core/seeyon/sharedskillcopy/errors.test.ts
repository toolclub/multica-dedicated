// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  isForeignAgentPolicyDenial,
  isSharedSkillCopyNameExhausted,
  readSharedSkillCopyCapExceeded,
} from "./errors";

const apiError = (status: number, body: unknown) => ({ status, body });

describe("shared skill copy error codes", () => {
  it("recognizes the policy denial", () => {
    expect(
      isForeignAgentPolicyDenial(
        apiError(409, {
          error: "denied",
          code: "workspace_foreign_agent_policy_denied",
        }),
      ),
    ).toBe(true);
  });

  it("recognizes an exhausted rename budget", () => {
    expect(
      isSharedSkillCopyNameExhausted(
        apiError(409, {
          error: "no free name",
          code: "shared_skill_copy_name_exhausted",
        }),
      ),
    ).toBe(true);
  });

  it("does not confuse either 409 with an agent-name conflict", () => {
    expect(isForeignAgentPolicyDenial(apiError(409, { error: "taken" }))).toBe(
      false,
    );
    expect(
      isSharedSkillCopyNameExhausted(apiError(409, { error: "taken" })),
    ).toBe(false);
    expect(isForeignAgentPolicyDenial(new Error("conflict"))).toBe(false);
  });

  it("reads the structured cap refusal", () => {
    expect(
      readSharedSkillCopyCapExceeded(
        apiError(413, {
          error: "too large",
          code: "shared_skill_copy_cap_exceeded",
          category: "bundle_size",
          limit: "8 MiB",
        }),
      ),
    ).toEqual({ category: "bundle_size", limit: "8 MiB" });
  });

  it("ignores malformed or unrelated 413s", () => {
    expect(readSharedSkillCopyCapExceeded(apiError(413, { error: "no" }))).toBeNull();
    expect(
      readSharedSkillCopyCapExceeded(
        apiError(413, {
          code: "shared_skill_copy_cap_exceeded",
          category: "unknown",
          limit: "1 MiB",
        }),
      ),
    ).toBeNull();
    expect(
      readSharedSkillCopyCapExceeded(
        apiError(413, {
          code: "shared_skill_copy_cap_exceeded",
          category: "file_size",
        }),
      ),
    ).toBeNull();
  });
});
