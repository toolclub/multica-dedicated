import { renderHook } from "@testing-library/react";
import { configStore } from "@multica/core/config";
import { afterEach, expect, it, vi } from "vitest";
import { useWhatsNew } from "./use-whats-new";

vi.mock("@multica/core/auth", async () => {
  const { create } = await import("zustand");
  return { useAuthStore: create(() => ({ user: null })) };
});

const initial = configStore.getState();
afterEach(() => { configStore.setState(initial, true); });

it.each(["self_host", "unknown", "cloud"] as const)(
  "only advertises workspace subscriptions on cloud (%s)",
  (daemonSetupTarget) => {
    configStore.setState({ daemonSetupTarget, serverVersion: "0.16.0" });
    const { result } = renderHook(() => useWhatsNew());
    const visible = result.current.visible;
    const highlights = visible.flatMap((release) => release.highlights);
    expect(highlights.length).toBeGreaterThan(1);
    expect(visible.every((release) => release.highlights.length > 0)).toBe(true);
    expect(highlights.some((item) => item.id === "workspace-plans")).toBe(daemonSetupTarget === "cloud");
  },
);
