"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { boundWorkdirOptions, setBoundWorkdir, type BoundWorkdir } from "@multica/core/seeyon/agents";
import { ApiError } from "@multica/core/api";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";
import { SettingsRow } from "../../settings/components/settings-layout";

type Props = {
  wsId: string;
  viewerId: string;
  agentId: string;
  runtimeId: string | null;
  confined: boolean;
};

export function BoundWorkdirField(props: Props) {
  const { t } = useT("agents");
  const { wsId, viewerId, agentId, runtimeId, confined } = props;
  const options = boundWorkdirOptions(wsId, viewerId, agentId, runtimeId, confined);
  const query = useQuery(options);
  return (
    <SettingsRow
      label={t(($) => $.inspector.bound_workdir.label)}
      description={t(($) => $.inspector.bound_workdir.hint)}
      size="text"
    >
      {query.data ? (
        <BoundWorkdirForm
          key={JSON.stringify([agentId, runtimeId, query.data.revision, query.data.stale])}
          props={props}
          value={query.data}
          reload={async () => (await query.refetch()).isSuccess}
        />
      ) : query.isError ? (
        <Button size="sm" variant="outline" onClick={() => void query.refetch()}>
          {t(($) => $.inspector.bound_workdir.retry)}
        </Button>
      ) : (
        <span role="status" className="text-muted-foreground">{t(($) => $.plaza.loading)}</span>
      )}
    </SettingsRow>
  );
}

function BoundWorkdirForm({ props, value, reload }: { props: Props; value: BoundWorkdir; reload: () => Promise<boolean> }) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const { wsId, viewerId, agentId, runtimeId, confined } = props;
  const [draft, setDraft] = useState(value.path);
  const next = draft.trim();
  const queryKey = boundWorkdirOptions(wsId, viewerId, agentId, runtimeId, confined).queryKey;
  const save = useMutation({
    mutationFn: (path: string) => setBoundWorkdir(wsId, agentId, value.runtimeId, path, value.revision),
    onSuccess: (updated) => client.setQueryData(queryKey, updated),
  });
  const conflict = save.error instanceof ApiError && save.error.status === 409;
  const canSave = !conflict && value.canBind && value.runtimeId === runtimeId && !save.isPending &&
    next !== "" && (!value.sharedPaths || value.sharedPaths.includes(next)) && (next !== value.path || value.stale);
  const issue = value.reason === "bound_workdir_installation_managed"
    ? t(($) => $.inspector.bound_workdir.installed)
    : value.reason === "bound_workdir_confined"
      ? t(($) => $.inspector.bound_workdir.confined)
      : !value.canManage
        ? null
        : !value.canBind
        ? t(($) => $.inspector.bound_workdir.runtime_required)
        : value.stale
          ? t(($) => $.inspector.bound_workdir.stale)
          : null;
  return (
    <form className="min-w-0 space-y-2" aria-busy={save.isPending} onSubmit={(event) => {
      event.preventDefault();
      if (canSave) save.mutate(next);
    }}>
      {value.sharedPaths ? (
        <select className="w-full rounded-md border border-input bg-background p-2 text-body" aria-label={t(($) => $.inspector.bound_workdir.label)} value={draft} onChange={(e) => setDraft(e.target.value)} disabled={!value.canBind || save.isPending}>
          <option value="">—</option>
          {[...new Set([value.path, ...value.sharedPaths])].filter(Boolean).map((path) => <option key={path} value={path}>{path}</option>)}
        </select>
      ) : <Input
        aria-label={t(($) => $.inspector.bound_workdir.label)}
        placeholder={t(($) => $.inspector.prop_confined_workdir_placeholder)}
        value={draft}
        disabled={!value.canBind || save.isPending}
        onChange={(event) => setDraft(event.target.value)}
      />}
      {value.sharedPaths && <p className="text-caption text-muted-foreground">{t(($) => $.inspector.bound_workdir.shared_paths)}</p>}
      {issue && <p className="text-caption text-muted-foreground">{issue}</p>}
      {save.isError && (
        <div role="alert" className="text-caption text-destructive">
          {conflict ? t(($) => $.inspector.bound_workdir.changed) : t(($) => $.inspector.bound_workdir.failed)}
          {conflict && <Button type="button" size="sm" variant="outline" onClick={async () => {
            if (await reload()) save.reset();
          }}>{t(($) => $.inspector.bound_workdir.retry)}</Button>}
        </div>
      )}
      {value.canManage && (value.canBind || value.configured) && (
        <div className="flex flex-wrap items-center gap-2">
          {value.canBind && <Button type="submit" size="sm" disabled={!canSave}>{t(($) => $.inspector.bound_workdir.save)}</Button>}
          {value.configured && <Button type="button" size="sm" variant="outline" disabled={save.isPending || conflict} onClick={() => save.mutate("")}>{t(($) => $.inspector.bound_workdir.clear)}</Button>}
        </div>
      )}
    </form>
  );
}
