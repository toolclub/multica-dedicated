// @vitest-environment node
import { describe, expect, it } from "vitest";

import {
  canChatWithSharedBuiltinAgent,
  isSharedBuiltinAgent,
  sharedAgentDisplayName,
} from "./shared-display";

const mika = {
  name: "Mika",
  system_key: "mika",
  shared_by: "sharer-1",
} as const;

describe("isSharedBuiltinAgent", () => {
  it("requires both a system key and a share row", () => {
    expect(isSharedBuiltinAgent(mika)).toBe(true);
    expect(isSharedBuiltinAgent({ system_key: "mika" })).toBe(false);
    expect(isSharedBuiltinAgent({ shared_by: "sharer-1" })).toBe(false);
  });
});

describe("canChatWithSharedBuiltinAgent", () => {
  it("only the sharer may chat with a shared built-in agent", () => {
    expect(canChatWithSharedBuiltinAgent(mika, "sharer-1")).toBe(true);
    expect(canChatWithSharedBuiltinAgent(mika, "someone-else")).toBe(false);
    expect(canChatWithSharedBuiltinAgent(mika, null)).toBe(false);
  });

  it("leaves local and ordinary shared agents alone", () => {
    expect(canChatWithSharedBuiltinAgent({ system_key: "mika" }, "x")).toBe(true);
    expect(canChatWithSharedBuiltinAgent({ shared_by: "s" }, "x")).toBe(true);
  });
});

describe("sharedAgentDisplayName", () => {
  it("appends the sharer's name to a shared Mika", () => {
    expect(sharedAgentDisplayName(mika, "梁宇笛")).toBe("Mika（梁宇笛）");
  });

  it("keeps the name when the sharer cannot be resolved", () => {
    expect(sharedAgentDisplayName(mika, null)).toBe("Mika");
  });

  it("does not touch local or non-builtin agents", () => {
    expect(sharedAgentDisplayName({ name: "Mika", system_key: "mika" }, "梁宇笛")).toBe("Mika");
    expect(sharedAgentDisplayName({ name: "Bot", shared_by: "s" }, "梁宇笛")).toBe("Bot");
  });
});
