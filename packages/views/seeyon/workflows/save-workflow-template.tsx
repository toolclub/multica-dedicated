"use client";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import {
  workflowApi,
  workflowKeys,
  workflowLibraryHref,
  type WorkflowGraph,
} from "@multica/core/seeyon/workflows";
import {
  reusableGraph,
  reusableSteps,
  type TemplateStep,
} from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

export function SaveWorkflowTemplate({
  wsId,
  referenceId,
}: {
  wsId: string;
  referenceId: string;
}) {
  const { t } = useT("workflowOrchestration");
  const [open, setOpen] = useState(false);
  const [created, setCreated] = useState("");
  const paths = useWorkspacePaths();
  const client = useQueryClient();
  const save = useMutation({
    mutationFn: ({ name, graph }: { name: string; graph: WorkflowGraph }) =>
      workflowApi.createTemplate(name, graph),
    onSuccess: (doc) => {
      void client.invalidateQueries({ queryKey: workflowKeys.all(wsId) });
      setCreated(doc.id);
      setOpen(false);
    },
  });
  const reference = useQuery({
    queryKey: [...workflowKeys.all(wsId), "derive-template", referenceId],
    queryFn: () => workflowApi.get(referenceId),
    enabled: open,
  });
  return (
    <>
      <Button
        size="xs"
        variant="outline"
        onClick={() => {
          save.reset();
          setOpen(true);
        }}
      >
        {t(($) => $.library.saveTemplate)}
      </Button>
      {created && (
        <AppLink
          className="ms-2 text-caption text-link hover:underline"
          href={
            workflowLibraryHref(paths.settings()) +
            "&workflowTemplate=" +
            encodeURIComponent(created)
          }
        >
          {t(($) => $.library.openDraft)}
        </AppLink>
      )}
      {open && (
        <Dialog
          open
          onOpenChange={(v) => {
            if (!v && !save.isPending) setOpen(false);
          }}
        >
          <DialogContent className="sm:max-w-xl">
            <DialogHeader>
              <DialogTitle>{t(($) => $.library.saveTemplate)}</DialogTitle>
              <DialogDescription>
                {t(($) => $.library.saveTemplateHint)}
              </DialogDescription>
            </DialogHeader>
            {reference.isPending ? (
              <p>{t(($) => $.editor.loading)}</p>
            ) : !reference.data?.activeGraph ? (
              <Button
                variant="outline"
                onClick={() => void reference.refetch()}
              >
                {t(($) => $.editor.retry)}
              </Button>
            ) : (
              <TemplateReview
                source={reference.data.activeGraph}
                onClose={() => setOpen(false)}
                pending={save.isPending}
                failed={save.isError}
                onSave={(name, graph) => save.mutate({ name, graph })}
              />
            )}
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}

function TemplateReview({
  source,
  onClose,
  onSave,
  pending,
  failed,
}: {
  source: WorkflowGraph;
  onClose: () => void;
  onSave: (name: string, graph: WorkflowGraph) => void;
  pending: boolean;
  failed: boolean;
}) {
  const { t } = useT("workflowOrchestration");
  const [name, setName] = useState("");
  const [criteria, setCriteria] = useState(false);
  const [steps, setSteps] = useState(() => reusableSteps(source));
  const graph = reusableGraph(source, steps, criteria);
  function change(id: string, patch: Partial<TemplateStep>) {
    setSteps((old) =>
      old.map((row) => (row.sourceId === id ? { ...row, ...patch } : row)),
    );
  }
  return (
    <>
      <label className="grid gap-1 text-body-sm">
        {t(($) => $.editor.name)}
        <Input
          value={name}
          maxLength={200}
          onChange={(e) => setName(e.target.value)}
        />
      </label>
      <label className="flex items-center gap-2 text-body-sm">
        <Checkbox
          checked={criteria}
          onCheckedChange={checked => setCriteria(checked)}
        />
        {t(($) => $.library.copyCriteria)}
      </label>
      <div className="max-h-[45vh] space-y-2 overflow-y-auto">
        {steps.map((step) => (
          <div key={step.sourceId} className="grid gap-2 rounded-md border p-2">
            <label className="flex items-center gap-2">
              <Checkbox
                checked={step.included}
                onCheckedChange={checked =>
                  change(step.sourceId, { included: checked })
                }
              />
              {step.title}
            </label>
            {step.included && (
              <Input
                aria-label={t(($) => $.editor.title)}
                value={step.title}
                onChange={(e) =>
                  change(step.sourceId, { title: e.target.value })
                }
              />
            )}
            {criteria && step.included && (
              <>
                <label>
                  {t(($) => $.editor.deliverable)}
                  <Input
                    value={step.deliverable}
                    onChange={(e) =>
                      change(step.sourceId, { deliverable: e.target.value })
                    }
                  />
                </label>
                <label>
                  {t(($) => $.editor.acceptance)}
                  <Input
                    value={step.acceptance}
                    onChange={(e) =>
                      change(step.sourceId, { acceptance: e.target.value })
                    }
                  />
                </label>
              </>
            )}
          </div>
        ))}
        {graph.edges.map((edge) => (
          <p key={edge.id} className="text-caption text-muted-foreground">
            {graph.nodes.find((node) => node.id === edge.source)?.title} →{" "}
            {graph.nodes.find((node) => node.id === edge.target)?.title}
            {edge.kind === "feedback" && (
              <> · {edge.label || t(($) => $.editor.feedback)}</>
            )}
          </p>
        ))}
      </div>
      {failed && (
        <p role="alert" className="text-destructive">
          {t(($) => $.editor.failed)}
        </p>
      )}
      <DialogFooter>
        <Button variant="outline" disabled={pending} onClick={onClose}>
          {t(($) => $.editor.cancel)}
        </Button>
        <Button
          disabled={
            pending ||
            !name.trim() ||
            !graph.nodes.length ||
            graph.nodes.some((node) => !node.title)
          }
          onClick={() => onSave(name.trim(), graph)}
        >
          {t(($) => $.editor.saveDraft)}
        </Button>
      </DialogFooter>
    </>
  );
}
