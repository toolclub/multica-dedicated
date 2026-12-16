"use client";

import { useQuery } from "@tanstack/react-query";
import { boundWorkdirOptions } from "@multica/core/seeyon/agents";
import { readConfinedWorkdir } from "@multica/core/seeyon/confinedworkdir";
import type { Agent } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { ArrowRight, FolderOpen } from "@multica/ui/icons";
import { useT } from "../../i18n";

export function BoundWorkdirSummary({
  agent,
  userId,
  wsId,
  installationRoot,
  onOpenSettings,
}: {
  agent: Agent;
  userId: string;
  wsId: string;
  installationRoot?: string;
  onOpenSettings: () => void;
}) {
  const { t } = useT("agents");
  const query = useQuery(
    boundWorkdirOptions(
      wsId,
      userId,
      agent.id,
      agent.runtime_id ?? null,
      readConfinedWorkdir(agent) !== "",
    ),
  );
  const binding = query.data;
  const installed = binding?.reason === "bound_workdir_installation_managed";
  const path = installed ? installationRoot : binding?.path;
  const status = installed
    ? t(($) => $.inspector.bound_workdir.installed)
    : binding?.stale
      ? t(($) => $.inspector.bound_workdir.stale)
      : t(($) => $.inspector.bound_workdir.unbound);
  const canOpenSettings = binding?.canManage && !binding.configured && !installed;

  return (
    <div className="flex flex-wrap items-center gap-3 rounded-xl border border-border bg-background px-4 py-3">
      <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-muted text-muted-foreground">
        <FolderOpen aria-hidden="true" className="size-4" />
      </span>
      <div className="min-w-0 flex-1 basis-48 space-y-0.5">
        <p className="text-body font-medium">{t(($) => $.inspector.bound_workdir.summary_label)}</p>
        {query.isError ? (
          <p className="text-caption text-muted-foreground">{t(($) => $.inspector.bound_workdir.read_failed)}</p>
        ) : !binding ? (
          <p role="status" className="text-caption text-muted-foreground">{t(($) => $.plaza.loading)}</p>
        ) : (
          <>
            {path && <code className="block break-all text-caption text-muted-foreground">{path}</code>}
            {(!path || binding.stale) && <p className="text-caption text-muted-foreground">{status}</p>}
          </>
        )}
      </div>
      {query.isError ? (
        <Button type="button" variant="outline" size="sm" onClick={() => void query.refetch()}>
          {t(($) => $.plaza.retry)}
        </Button>
      ) : canOpenSettings && (
        <Button type="button" variant="outline" size="sm" onClick={onOpenSettings}>
          {t(($) => $.inspector.bound_workdir.open_settings)}
          <ArrowRight aria-hidden="true" className="size-3.5" />
        </Button>
      )}
    </div>
  );
}
