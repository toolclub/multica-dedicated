import { act, renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { useAgentMaintenanceNavigation } from "./agent-maintenance-navigation";

it("reuses native dirty confirmation but never allows navigation during a runtime write", () => {
  const notify = vi.fn();
  const {result} = renderHook(() => useAgentMaintenanceNavigation(notify));
  act(() => result.current.onDirtyChange(true));
  expect(notify).toHaveBeenLastCalledWith(true);
  expect(result.current.canNavigate()).toBe(true);
  act(() => result.current.onBusyChange(true));
  expect(result.current.canNavigate()).toBe(false);
  act(() => result.current.onDirtyChange(false));
  expect(notify).toHaveBeenLastCalledWith(true);
  expect(result.current.canNavigate()).toBe(false);
  act(() => result.current.onBusyChange(false));
  expect(notify).toHaveBeenLastCalledWith(false);
  expect(result.current.canNavigate()).toBe(true);
});
