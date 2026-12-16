import { create } from "zustand";
import { defaultStorage } from "../../platform/storage";
import { createSafeId } from "../../utils";
import {
  createDraftRepository,
  type DraftBaseline,
  type DraftStorage,
} from "./draft-records";
import {
  restoreWorkflowDraft,
  serializeDraft,
  type CachedDraft,
  type WorkflowDraftBackup,
  type WorkflowEditorDraft,
} from "./draft-types";

export * from "./draft-types";

type EditorSession = { scope: string; baseline: DraftBaseline };
interface DraftState {
  references: Record<string, string>;
  editors: Record<string, CachedDraft>;
  backups: Record<string, WorkflowDraftBackup[]>;
  storageFailed: boolean;
  beginEditorSession: (scope: string) => string;
  endEditorSession: (session: string) => void;
  backupEditorDraft: (scope: string, draft: WorkflowEditorDraft) => boolean;
  setReference: (scope: string, id?: string) => boolean;
  setEditorDraft: (
    scope: string,
    draft: WorkflowEditorDraft,
    session?: string,
  ) => boolean;
  clearEditorDraft: (scope: string, session?: string) => boolean;
}

export function createWorkflowDraftStore(storage: DraftStorage) {
  const repository = createDraftRepository(storage);
  const writer = createSafeId();
  const sessions = new Map<string, EditorSession>();
  const initial = new Map(
    repository.scopes().map((scope) => [scope, repository.baseline(scope)]),
  );
  const defaultSessions = new Map<string, string>();
  const persisted = new Map<string, string>();
  const sessionFor = (scope: string, id?: string): [string, EditorSession] => {
    if (id && sessions.get(id)?.scope === scope) return [id, sessions.get(id)!];
    let fallback = defaultSessions.get(scope);
    if (!fallback) {
      fallback = createSafeId();
      defaultSessions.set(scope, fallback);
      sessions.set(fallback, { scope, baseline: initial.get(scope) ?? {} });
      const current = repository.snapshot(scope).editor;
      if (current)
        persisted.set(
          fallback,
          serializeDraft({ ...current, updatedAt: undefined }),
        );
    }
    return [fallback, sessions.get(fallback)!];
  };
  const store = create<DraftState>()((set, get) => {
    const updateEditor = (
      scope: string,
      draft: WorkflowEditorDraft | undefined,
      sessionId?: string,
    ) => {
      const [id, session] = sessionFor(scope, sessionId);
      const editors = { ...get().editors };
      const content =
        draft &&
        (() => {
          const { picker: _picker, expanded: _expanded, ...value } = draft;
          return value;
        })();
      const serialized = serializeDraft(content);
      if (persisted.get(id) === serializeDraft(content) && !get().storageFailed)
        return true;
      if (content) editors[scope] = { ...content, updatedAt: Date.now() };
      else delete editors[scope];
      set({ editors });
      if (persisted.get(id) === serialized && !get().storageFailed) return true;
      try {
        const editor = content ? editors[scope] : undefined;
        const written = repository.write(
          scope,
          id,
          "editor",
          { editor },
          session.baseline,
        );
        session.baseline = {
          ...written.replaces,
          [written.key]: written.revision,
        };
        persisted.set(id, serialized);
        publish(scope);
        set({ storageFailed: false });
        return true;
      } catch {
        set({ storageFailed: true });
        return false;
      }
    };
    return {
      references: {},
      editors: {},
      backups: {},
      storageFailed: repository.failed,
      beginEditorSession: (scope) => {
        try {
          repository.refreshScope(scope);
        } catch {
          /* The next flush reports the storage failure. */
        }
        const id = createSafeId();
        sessions.set(id, { scope, baseline: repository.baseline(scope) });
        const current = repository.snapshot(scope).editor;
        if (current)
          persisted.set(
            id,
            serializeDraft({ ...current, updatedAt: undefined }),
          );
        return id;
      },
      endEditorSession: (id) => {
        sessions.delete(id);
        persisted.delete(id);
      },
      setReference: (scope, reference) => {
        const references = { ...get().references };
        if (reference) references[scope] = reference;
        else delete references[scope];
        set({ references });
        try {
          repository.write(
            scope,
            writer,
            "reference",
            { reference },
            repository.baseline(scope, "reference"),
          );
          set({ storageFailed: false });
          return true;
        } catch {
          set({ storageFailed: true });
          return false;
        }
      },
      setEditorDraft: (scope, draft, id) =>
        updateEditor(scope, draft.dirty ? draft : undefined, id),
      clearEditorDraft: (scope, id) => {
        if (!id) sessionFor(scope)[1].baseline = repository.baseline(scope);
        return updateEditor(scope, undefined, id);
      },
      backupEditorDraft: (scope, draft) => {
        const { picker: _picker, expanded: _expanded, ...content } = draft;
        const backup = {
          id: createSafeId(),
          draft: {
            ...structuredClone(content),
            dirty: true,
            updatedAt: Date.now(),
          },
        };
        set({
          backups: {
            ...get().backups,
            [scope]: [...(get().backups[scope] ?? []), backup].slice(-20),
          },
        });
        try {
          repository.write(scope, writer, "backup", { backup }, {});
          set({ storageFailed: false });
          return true;
        } catch {
          set({ storageFailed: true });
          return false;
        }
      },
    };
  });
  const publish = (onlyScope?: string) => {
    const editors = onlyScope
      ? { ...store.getState().editors }
      : ({} as Record<string, CachedDraft>);
    const references = onlyScope
      ? { ...store.getState().references }
      : ({} as Record<string, string>);
    const backups = onlyScope
      ? { ...store.getState().backups }
      : ({} as Record<string, WorkflowDraftBackup[]>);
    for (const scope of onlyScope ? [onlyScope] : repository.scopes()) {
      const snapshot = repository.snapshot(scope);
      if (snapshot.editor && restoreWorkflowDraft(snapshot.editor))
        editors[scope] = snapshot.editor;
      else delete editors[scope];
      if (snapshot.reference) references[scope] = snapshot.reference;
      else delete references[scope];
      if (snapshot.backups.length) backups[scope] = snapshot.backups;
      else delete backups[scope];
    }
    store.setState({
      editors,
      references,
      backups,
      storageFailed: repository.failed,
    });
  };
  const rehydrate = () => {
    repository.hydrate();
    publish();
  };
  publish();
  repository.subscribe(publish);
  return Object.assign(store, { persist: { rehydrate } });
}

// Immutable scopes keep delayed flushes attached to the editor's workspace.
export const useWorkflowDraftStore = createWorkflowDraftStore(defaultStorage);
