"use client";

import { useQuery } from "@tanstack/react-query";
import type { Agent } from "@multica/core/types";
import { agentMemoryOptions, plazaInstallationsOptions } from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { MemoryNotebook } from "./memory-notebook";
import { BoundWorkdirSummary } from "./bound-workdir-summary";
import { MaintenanceExplorer } from "./maintenance-explorer";

/** Additive workspace and experience page; skills stay in the native Skills tab. */
export function AgentCapabilityInventory({
  agent,
  userId,
  wsId,
  onDirtyChange,
  onBusyChange,
  onOpenSettings,
}: {
  agent: Agent;
  userId: string;
  wsId: string;
  onDirtyChange?: (dirty: boolean) => void;
  onBusyChange?: (busy: boolean) => void;
  onOpenSettings: () => void;
}) {
  const { t } = useT("agents");
  const installations = useQuery({
    ...plazaInstallationsOptions(userId, wsId),
    enabled: agent.owner_id === userId,
  });
  const memory = agentMemoryOptions(userId, wsId, { agentId: agent.id });
  const sharedEntries = useQuery({
    ...memory,
    enabled: memory.enabled && agent.owner_id !== userId,
  });
  const installed = installations.data?.items.find(
    (item) => item.agentId === agent.id && item.workspaceId === wsId,
  );
  const directory = (
    <BoundWorkdirSummary
      agent={agent}
      userId={userId}
      wsId={wsId}
      installationRoot={installed?.localRoot}
      onOpenSettings={onOpenSettings}
    />
  );
  if (agent.owner_id !== userId) {
    return (
      <div className="space-y-5">
        {directory}
        {sharedEntries.data?.items.some((entry) => entry.scope === "listing") && (
          <details>
            <summary>{t(($) => $.plaza.lifecycle.public_memory)}</summary>
            <MemoryNotebook userId={userId} wsId={wsId} scope={{ agentId: agent.id }} origin="public" />
          </details>
        )}
        <MemoryNotebook
          userId={userId}
          wsId={wsId}
          scope={{ agentId: agent.id }}
          origin="personal"
          onDirtyChange={onDirtyChange}
          onBusyChange={onBusyChange}
        />
      </div>
    );
  }
  return (
    <div className="min-w-0 space-y-4">
      {directory}
      {installations.error && (
        <p role="alert" className="text-body text-destructive">
          {t(($) => $.plaza.catalog.load_failed)}
          <Button variant="ghost" onClick={() => void installations.refetch()}>
            {t(($) => $.plaza.retry)}
          </Button>
        </p>
      )}
      <MaintenanceExplorer
        key={`${userId}:${wsId}:${agent.id}`}
        agent={agent}
        userId={userId}
        wsId={wsId}
        installation={installed}
        onDirtyChange={onDirtyChange}
        onBusyChange={onBusyChange}
      />
    </div>
  );
}
