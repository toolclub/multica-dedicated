import { z } from "zod";
import { createDraftStore } from "../../drafts/create-draft-store";

export const emptyIntake = { projectId: "", version: "", module: "" };
type Intake = typeof emptyIntake;
const storedIntakes = z.record(
  z.string(),
  z.object({ projectId: z.string(), version: z.string(), module: z.string() }),
);
export const useWorkflowIntakeDraft = createDraftStore<{
  entries: Record<string, Intake>;
}>({
  storageKey: "multica_workflow_requirement_intake",
  emptyData: { entries: {} },
  hasMeaningful: (value) => Object.keys(value.entries).length > 0,
  migrateData: (value) => {
    const parsed = z.object({ entries: storedIntakes }).safeParse(value);
    return parsed.success ? parsed.data : {};
  },
});

export function updateWorkflowIntake(key: string, patch: Partial<Intake>) {
  const store = useWorkflowIntakeDraft.getState();
  const entries = {
    ...store.draft.entries,
    [key]: { ...emptyIntake, ...store.draft.entries[key], ...patch },
  };
  store.setDraft({ entries });
}

// Sending a prepared message must not clear fields edited during the request.
export function consumeWorkflowIntake(key: string, sent: Intake) {
  const store = useWorkflowIntakeDraft.getState();
  if (store.draft.entries[key] !== sent) return;
  const entries = { ...store.draft.entries };
  delete entries[key];
  store.setDraft({ entries });
}
