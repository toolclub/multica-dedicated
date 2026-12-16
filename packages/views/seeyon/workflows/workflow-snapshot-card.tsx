"use client";
import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { GitBranch } from "@multica/ui/icons";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  workflowApi,
  type WorkflowDocument,
  type WorkflowRevision,
} from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { WorkflowDialog } from "./workflow-dialog";
import { useWorkflowCopy } from "./copy";
export function WorkflowSnapshotCard({
  id,
  revision,
}: {
  id: string;
  revision: number;
}) {
  const wsId = useWorkspaceId();
  const c = useWorkflowCopy();
  const [value, setValue] = useState<{
    document: WorkflowDocument;
    snapshot: WorkflowRevision;
  }>();
  const load = useMutation({
    mutationFn: async () => {
      const document = await workflowApi.get(id);
      const versions = await workflowApi.revisions(document);
      const snapshot = versions.find((v) => v.revision === revision);
      if (!snapshot) throw new Error(c.unavailable);
      return { document, snapshot };
    },
    onSuccess: setValue,
  });
  return (
    <div className="mt-2">
      <Button
        size="sm"
        variant="outline"
        disabled={load.isPending}
        onClick={() => load.mutate()}
      >
        <GitBranch className="size-4" />
        {`${c.snapshot} · v${revision}`}
      </Button>
      {load.isError && (
        <p role="alert" className="text-caption text-destructive">
          {c.unavailable}
        </p>
      )}
      {value && (
        <WorkflowDialog
          wsId={wsId}
          document={value.document}
          initialSnapshot={value.snapshot}
          readOnly
          onClose={() => setValue(undefined)}
          onSaved={() => {}}
        />
      )}
    </div>
  );
}
