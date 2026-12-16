"use client";

import { useCallback, useMemo, useRef } from "react";

/** Reuse the native unsaved-edit dialog while keeping runtime-write guards local. */
export function useAgentMaintenanceNavigation(onDirtyChange: (dirty: boolean) => void) {
  const dirty = useRef(false);
  const busy = useRef(false);
  const updateDirty = useCallback((value: boolean) => {
    dirty.current = value;
    onDirtyChange(value || busy.current);
  }, [onDirtyChange]);
  const updateBusy = useCallback((value: boolean) => {
    busy.current = value;
    onDirtyChange(value || dirty.current);
  }, [onDirtyChange]);
  const canNavigate = useCallback(() => !busy.current, []);
  return useMemo(() => ({onDirtyChange: updateDirty, onBusyChange: updateBusy, canNavigate}), [updateDirty, updateBusy, canNavigate]);
}
