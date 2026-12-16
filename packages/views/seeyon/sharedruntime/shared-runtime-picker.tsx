"use client";
import type { ComponentProps } from "react";
import { canBindAgentRuntime } from "@multica/core/seeyon/sharedruntime";
import { RuntimePicker } from "../../agents/components/inspector/runtime-picker";

/** Show public machines immediately, while preserving private owner boundaries. */
export function SharedRuntimePicker({agentOwnerId,...props}: Omit<ComponentProps<typeof RuntimePicker>,"canSelect"|"initialFilter"> & {agentOwnerId:string|null}) {
 return <RuntimePicker {...props} initialFilter="all" canSelect={runtime=>canBindAgentRuntime(runtime,props.currentUserId,agentOwnerId)} />;
}
