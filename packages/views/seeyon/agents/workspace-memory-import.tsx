"use client";

import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "@multica/ui/icons";
import {
  agentMemoryKeys,
  workspaceFileApi,
  workspaceFileKeys,
  workspaceFilePending,
  type WorkspaceFileOptions,
} from "@multica/core/seeyon/agents";
import { createSafeId } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

const path = ".memory/entries";

export function WorkspaceMemoryImport({
  options,
  userId,
  wsId,
  disabled,
}: {
  options: WorkspaceFileOptions;
  userId: string;
  wsId: string;
  disabled: boolean;
}) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const [operationId, setOperationId] = useState("");
  const requestId = useRef("");
  const start = useMutation({
    mutationFn: () => {
      requestId.current ||= createSafeId();
      return workspaceFileApi.start(wsId, {
        agentId: options.agentId,
        action: "import_memory",
        path,
        expectedBindingKey: options.bindingKey,
        requestId: requestId.current,
      });
    },
    onSuccess: (op) => {
      setOperationId(op.id);
      requestId.current = "";
    },
    retry: false,
  });
  const attempt = useQuery({
    queryKey: workspaceFileKeys.operation(
      userId,
      wsId,
      options.agentId,
      operationId,
    ),
    queryFn: () => workspaceFileApi.operation(wsId, operationId),
    enabled: !!operationId,
    refetchInterval: (q) =>
      !q.state.error &&
      (!q.state.data || workspaceFilePending(q.state.data.status))
        ? 1200
        : false,
    retry: false,
  });
  const op = attempt.data;
  const matched =
    op &&
    op.id === operationId &&
    op.agentId === options.agentId &&
    op.runtimeId === options.runtimeId &&
    op.path === path &&
    op.action === "import_memory";
  const done = matched && op.status === "completed";
  const summary = done ? op.importSummary : null;
  useEffect(() => {
    if (done)
      void client.invalidateQueries({
        queryKey: agentMemoryKeys.all(userId, wsId),
      });
  }, [client, done, operationId, userId, wsId]);
  const pending =
    start.isPending ||
    (!!operationId &&
      !attempt.error &&
      (!op || workspaceFilePending(op.status)));
  const failure = start.error || attempt.error || (op && !pending && !summary);
  const refresh = () => {
    if (attempt.error && operationId) {
      void attempt.refetch();
      return;
    }
    setOperationId("");
    start.mutate();
  };
  if (!options.localRoot) return null;
  return (
    <div className="space-y-2 rounded-lg border p-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span className="break-all font-mono text-caption">
          {options.localRoot}/{path}/
        </span>
        <Button
          size="sm"
          variant="outline"
          disabled={disabled || pending || !options.importSupported || !options.bindingKey}
          onClick={refresh}
        >
          <RefreshCw className={pending ? "size-4 animate-spin motion-reduce:animate-none" : "size-4"} />
          {t(($) => $.plaza.binding.import)}
        </Button>
      </div>
      <p className="text-caption text-muted-foreground">
        {!options.importSupported
          ? options.reason === "runtime_offline"
            ? t(($) => $.plaza.runtime_offline)
            : t(($) => $.plaza.binding.upgrade)
          : t(($) => $.plaza.binding.import_hint)}
      </p>
      {summary && (
        <p role="status" className="text-body">
          {t(($) => $.plaza.binding.summary, summary)}
        </p>
      )}
      {failure && (
        <p role="alert" className="text-body text-destructive">
          {t(($) => $.plaza.binding.import_failed)}
        </p>
      )}
    </div>
  );
}
