"use client";

import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Loader2, RefreshCw, Upload } from "@multica/ui/icons";
import {
  plazaApi,
  plazaKeys,
  plazaBootstrapOptions,
  plazaBootstrapEventsOptions,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

export function BootstrapManager({
  wsId,
  userId,
}: {
  wsId: string;
  userId: string;
}) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const registry = useQuery(plazaBootstrapOptions(userId, wsId));
  const canManage = registry.data?.canManage === true;
  const events = useQuery(plazaBootstrapEventsOptions(userId, wsId, canManage));
  const fileInput = useRef<HTMLInputElement>(null);
  const [commit, setCommit] = useState("");
  async function refresh() {
    await Promise.all([
      client.invalidateQueries({ queryKey: plazaKeys.bootstrap(userId, wsId) }),
      client.invalidateQueries({
        queryKey: plazaKeys.bootstrapEvents(userId, wsId),
      }),
    ]);
  }
  const upload = useMutation({
    mutationFn: async () => {
      const file = fileInput.current?.files?.[0];
      if (
        !file ||
        !file.size ||
        !file.name.toLowerCase().endsWith(".skill") ||
        file.size > 8 * 1024 * 1024
      )
        throw new Error(t(($) => $.plaza.baseline.file_invalid));
      if (commit && !/^[a-fA-F0-9]{40}$/.test(commit.trim()))
        throw new Error(t(($) => $.plaza.baseline.commit_invalid));
      return plazaApi.uploadBootstrap(wsId, file, commit.trim());
    },
    onSuccess: async () => {
      if (fileInput.current) fileInput.current.value = "";
      setCommit("");
      await refresh();
    },
  });
  const activate = useMutation({
    mutationFn: (id: string) => plazaApi.activateBootstrap(wsId, id),
    onSuccess: refresh,
  });
  return (
    <details className="rounded-xl border border-border p-4">
      <summary className="cursor-pointer text-body font-semibold">
        {t(($) => $.plaza.baseline.title)}
      </summary>
      <div className="mt-4 space-y-4">
        <div className="flex justify-between gap-3">
          <p className="max-w-3xl text-body text-muted-foreground">
            {canManage
              ? t(($) => $.plaza.baseline.manage_hint)
              : t(($) => $.plaza.baseline.member_hint)}
          </p>
          <Button
            variant="ghost"
            aria-label={t(($) => $.plaza.refresh)}
            onClick={() => void refresh()}
          >
            <RefreshCw className="size-4" />
          </Button>
        </div>
        {registry.isPending && <p>{t(($) => $.plaza.loading)}</p>}
        {registry.error && (
          <p role="alert" className="text-body text-destructive">
            {t(($) => $.plaza.baseline.load_failed)}
          </p>
        )}
        {canManage && (
          <form
            className="grid gap-3 rounded-lg bg-muted/40 p-3 md:grid-cols-[1fr_1fr_auto]"
            onSubmit={(event) => {
              event.preventDefault();
              upload.mutate();
            }}
          >
            <label className="text-caption">
              {t(($) => $.plaza.baseline.file)}
              <Input ref={fileInput} type="file" accept=".skill" />
            </label>
            <label className="text-caption">
              {t(($) => $.plaza.baseline.commit)}
              <Input
                value={commit}
                onChange={(event) => setCommit(event.target.value)}
                maxLength={40}
              />
            </label>
            <Button
              type="submit"
              disabled={upload.isPending}
              className="self-end"
            >
              {upload.isPending ? (
                <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
              ) : (
                <Upload className="size-4" />
              )}
              {t(($) => $.plaza.baseline.upload)}
            </Button>
          </form>
        )}
        {(upload.error || activate.error) && (
          <p role="alert" className="text-body text-destructive">
            {upload.error instanceof Error
              ? upload.error.message
              : activate.error instanceof Error
                ? activate.error.message
                : t(($) => $.plaza.failed)}
          </p>
        )}
        {upload.isSuccess && (
          <p role="status" className="text-body text-muted-foreground">
            {t(($) => $.plaza.baseline.uploaded, { version: upload.data.version.version })}
          </p>
        )}
        {activate.isSuccess && (
          <p role="status" className="text-body text-muted-foreground">
            {t(($) => $.plaza.baseline.activated, { version: activate.data.version.version })}
          </p>
        )}
        <div className="space-y-2">
          {registry.data?.versions.map((version) => (
            <div
              key={version.id}
              className="flex flex-wrap items-center justify-between gap-3 rounded-lg border px-3 py-2"
            >
              <div className="min-w-0">
                <span className="text-body font-medium">{version.version}</span>
                {version.isDefault && (
                  <span className="ml-2 rounded-sm bg-muted px-2 py-0.5 text-caption">
                    {t(($) => $.plaza.baseline.default)}
                  </span>
                )}
                <p className="break-all font-mono text-caption text-muted-foreground">
                  {version.sha256}
                </p>
                {version.sourceCommit && (
                  <p className="font-mono text-caption text-muted-foreground">
                    {version.sourceCommit}
                  </p>
                )}
              </div>
              {canManage && !version.isDefault && (
                <Button
                  variant="outline"
                  disabled={activate.isPending}
                  onClick={() => activate.mutate(version.id)}
                >
                  {t(($) => $.plaza.baseline.activate)}
                </Button>
              )}
            </div>
          ))}
        </div>
        {canManage && (
          <details>
            <summary className="cursor-pointer text-caption font-medium">
              {t(($) => $.plaza.baseline.audit)}
            </summary>
            {events.error && (
              <p role="alert" className="text-caption text-destructive">
                {t(($) => $.plaza.baseline.load_failed)}
              </p>
            )}
            <ul className="mt-2 space-y-1 text-caption text-muted-foreground">
              {events.data?.items.map((event) => (
                <li key={event.id} className="break-all">
                  {event.createdAt} · {event.action} · {event.versionId} ·{" "}
                  {event.actorId}
                </li>
              ))}
            </ul>
          </details>
        )}
      </div>
    </details>
  );
}
