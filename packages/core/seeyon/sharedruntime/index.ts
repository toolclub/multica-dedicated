import type { RuntimeDevice } from "../../types";

/** A saved binding must also satisfy the runtime's execution owner fence. */
export function canBindAgentRuntime(runtime: Pick<RuntimeDevice, "owner_id" | "visibility">, editorId: string | null, agentOwnerId: string | null): boolean {
  if (!runtime.owner_id) return false;
  if (runtime.visibility === "public") return true;
  return runtime.visibility === "private" && !!editorId && runtime.owner_id === editorId && runtime.owner_id === agentOwnerId;
}
