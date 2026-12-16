"use client";

import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  memorySyncOptions,
  workspaceFileApi,
  workspaceFileKeys,
  type WorkspaceFileOptions,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

export function WorkspaceBindingForm({
  options,
  wsId,
  userId,
  disabled,
}: {
  options: WorkspaceFileOptions;
  wsId: string;
  userId: string;
  disabled: boolean;
}) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const [editing, setEditing] = useState(false);
  const [path, setPath] = useState(options.localRoot || options.suggestedRoot);
  const bind = useMutation({
    mutationFn: () =>
      workspaceFileApi.bind(
        wsId,
        options.agentId,
        options.runtimeId,
        options.localRoot,
        path.trim(),
        options.bindingKey ?? "",
      ),
    onSuccess: (updated) => {
      client.setQueryData(
        workspaceFileKeys.options(userId, wsId, options.agentId),
        updated,
      );
      setEditing(false);
      void client.invalidateQueries({
        queryKey: memorySyncOptions(userId, wsId, options.agentId).queryKey,
      });
    },
    onError: () =>
      client.invalidateQueries({
        queryKey: workspaceFileKeys.options(userId, wsId, options.agentId),
      }),
  });
  if (options.localRoot && !editing)
    return (
      <div className="flex flex-wrap items-center justify-between gap-3">
        <code className="break-all text-body">{options.localRoot}</code>
        {options.canBind && (
          <Button
            size="sm"
            variant="outline"
            disabled={disabled}
            onClick={() => {
              setPath(options.localRoot);
              setEditing(true);
            }}
          >
            {t(($) => $.plaza.binding.change)}
          </Button>
        )}
      </div>
    );
  if (!options.canBind)
    return (
      <p className="text-body text-muted-foreground">
        {t(($) => $.plaza.binding.runtime_needed)}
      </p>
    );
  return (
    <form
      className="space-y-3"
      onSubmit={(event) => {
        event.preventDefault();
        if (!disabled && !bind.isPending && path.trim() !== options.localRoot)
          bind.mutate();
      }}
    >
      <label className="block space-y-2 text-body font-medium">
        <span>{t(($) => $.plaza.binding.directory)}</span>
        <Input
          value={path}
          placeholder={t(($) => $.inspector.prop_confined_workdir_placeholder)}
          disabled={disabled || bind.isPending}
          onChange={(e) => setPath(e.target.value)}
        />
      </label>
      <p className="text-caption text-muted-foreground">
        {options.localRoot
          ? t(($) => $.plaza.binding.unlink_hint)
          : t(($) => $.plaza.binding.optional)}
      </p>
      {bind.isError && (
        <p role="alert" className="text-caption text-destructive">
          {t(($) => $.plaza.binding.failed)}
        </p>
      )}
      <div className="flex gap-2">
        <Button
          size="sm"
          type="submit"
          disabled={
            disabled || bind.isPending || path.trim() === options.localRoot
          }
        >
          {bind.isPending
            ? t(($) => $.plaza.loading)
            : options.localRoot && !path.trim()
              ? t(($) => $.plaza.binding.unlink)
              : t(($) => $.plaza.binding.save)}
        </Button>
        {editing && (
          <Button
            size="sm"
            type="button"
            variant="ghost"
            disabled={bind.isPending}
            onClick={() => setEditing(false)}
          >
            {t(($) => $.plaza.memory_manager.cancel)}
          </Button>
        )}
      </div>
    </form>
  );
}
