import type { StateStorage } from "zustand/middleware";
import { z } from "zod";
import { createSafeId } from "../../utils";
import {
  cachedDraftSchema,
  serializeDraft,
  restoreWorkflowDraft,
  WORKFLOW_DRAFT_TTL_MS,
  type CachedDraft,
  type WorkflowDraftBackup,
} from "./draft-types";

export type DraftStorage = StateStorage & {
  keys?: () => string[];
  subscribe?: (listener: (key: string) => void) => () => void;
};
const legacyPrefix = "multica_seeyon_workflow_drafts";
export const workflowDraftRecordPrefix = `${legacyPrefix}:v3:`;
const migrationReceiptPrefix = `${workflowDraftRecordPrefix}migration:`;
const backupSchema = z.object({ id: z.string(), draft: cachedDraftSchema });
const recordSchema = z.object({
  scope: z.string(),
  kind: z.enum(["editor", "reference", "backup"]),
  revision: z.string(),
  updatedAt: z.number(),
  replaces: z.record(z.string(), z.string()).default({}),
  migrationSource: z.string().optional(),
  editor: cachedDraftSchema.optional(),
  reference: z.string().optional(),
  backup: backupSchema.optional(),
});
type RecordEntry = Omit<z.infer<typeof recordSchema>, "editor" | "backup"> & {
  editor?: CachedDraft;
  backup?: WorkflowDraftBackup;
};
export type DraftBaseline = Record<string, string>;
const fingerprint = (entry: Pick<RecordEntry, "editor">) =>
  serializeDraft(entry.editor && { ...entry.editor, updatedAt: undefined });

function parseRecord(raw: string | null): RecordEntry | undefined {
  if (!raw) return;
  try {
    const result = recordSchema.safeParse(JSON.parse(raw));
    return result.success ? result.data : undefined;
  } catch {
    return;
  }
}

/** Indexed once on hydration; normal writes and external events touch one scope. */
export function createDraftRepository(storage: DraftStorage) {
  const records = new Map<string, RecordEntry>();
  const rawCache = new Map<string, string>();
  const scopes = new Map<string, Set<string>>();
  let failed = false;
  const read = (key: string) => {
    const raw = storage.getItem(key);
    if (raw != null && typeof raw !== "string") {
      throw new Error("Draft storage must confirm reads synchronously");
    }
    return raw;
  };
  const put = (key: string, value: string) => {
    const result = storage.setItem(key, value);
    if (result instanceof Promise) {
      void result.catch(() => {});
      throw new Error("Draft write is not confirmed");
    }
  };
  const remove = (key: string) => {
    const result = storage.removeItem(key);
    if (result instanceof Promise) {
      void result.catch(() => {});
      throw new Error("Draft removal is not confirmed");
    }
  };
  const forget = (key: string) => {
    const previous = records.get(key);
    if (previous) scopes.get(previous.scope)?.delete(key);
    records.delete(key);
    rawCache.delete(key);
  };
  const index = (key: string, entry: RecordEntry) => {
    forget(key);
    records.set(key, entry);
    rawCache.set(key, JSON.stringify(entry));
    const keys = scopes.get(entry.scope) ?? new Set<string>();
    keys.add(key);
    scopes.set(entry.scope, keys);
  };
  const entries = (scope: string) =>
    [...(scopes.get(scope) ?? [])].flatMap((key) =>
      records.has(key) ? [[key, records.get(key)!] as const] : [],
    );
  const expired = (entry: RecordEntry) =>
    (entry.editor?.updatedAt ?? entry.backup?.draft.updatedAt ?? entry.updatedAt) + WORKFLOW_DRAFT_TTL_MS <= Date.now();
  const immutable = (key: string, entry: RecordEntry) => key.endsWith(`:revision:${entry.revision}`);
  const observed = (baseline: DraftBaseline): DraftBaseline => {
    const inherited: DraftBaseline = {};
    for (const key of Object.keys(baseline)) Object.assign(inherited, records.get(key)?.replaces);
    Object.assign(inherited, baseline);
    return Object.fromEntries(Object.entries(inherited).filter(([key, revision]) => {
      const entry = records.get(key);
      return entry?.revision === revision;
    }));
  };
  const refreshScope = (scope: string) => {
    for (const [key] of entries(scope)) {
      const raw = read(key);
      if (raw === rawCache.get(key)) continue;
      const entry = parseRecord(raw);
      if (entry) {
        index(key, entry);
        rawCache.set(key, raw!);
      } else forget(key);
    }
  };
  const active = (scope: string, kind: RecordEntry["kind"]) => {
    const group = entries(scope).filter(([, entry]) => entry.kind === kind && !expired(entry));
    const replaced = new Set(
      group.flatMap(([, entry]) =>
        Object.entries(entry.replaces).map(
          ([key, revision]) => `${key}\0${revision}`,
        ),
      ),
    );
    return group
      .filter(([key, entry]) => !replaced.has(`${key}\0${entry.revision}`))
      .sort(
        (a, b) =>
          a[1].updatedAt - b[1].updatedAt ||
          a[1].revision.localeCompare(b[1].revision),
      );
  };
  const clean = (scope: string) => {
    const alive = new Set(
      [
        ...active(scope, "editor").slice(-21),
        ...active(scope, "reference").slice(-1),
        ...active(scope, "backup").slice(-20),
      ].map(([key]) => key),
    );
    for (const [key, entry] of entries(scope)) {
      // Older clients can still overwrite their mutable keys between a read
      // and a delete. Only a revision-specific key is safe to remove.
      if (immutable(key, entry) && (!alive.has(key) || expired(entry))) {
        remove(key);
        forget(key);
      }
    }
  };
  const migrate = (sourceKey: string, raw: string) => {
    let source: {
      state?: {
        editors?: Record<string, unknown>;
        references?: Record<string, unknown>;
        backups?: Record<string, unknown>;
      };
    } & Partial<RecordEntry>;
    try {
      source = JSON.parse(raw);
    } catch {
      return;
    }
    const converted: Array<Omit<RecordEntry, "revision" | "replaces">> = [];
    if (sourceKey.startsWith(`${legacyPrefix}:v2:`)) {
      const checked = recordSchema
        .omit({ revision: true, replaces: true })
        .extend({ updatedAt: z.number().optional() })
        .safeParse(source);
      if (!checked.success) return;
      source = { ...source, ...checked.data };
      if (!source.scope || !source.kind) return;
      const editor =
        source.editor && cachedDraftSchema.safeParse(source.editor);
      const backup = source.backup && backupSchema.safeParse(source.backup);
      if ((editor && !editor.success) || (backup && !backup.success)) return;
      converted.push({
        scope: source.scope,
        kind: source.kind,
        updatedAt:
          source.updatedAt ??
          source.editor?.updatedAt ??
          source.backup?.draft.updatedAt ??
          Date.now(),
        editor: editor?.success ? editor.data : undefined,
        backup: backup?.success ? backup.data : undefined,
        reference: source.reference,
      });
    } else {
      for (const [scope, value] of Object.entries(
        source.state?.editors ?? {},
      )) {
        const parsed = cachedDraftSchema.safeParse(value);
        if (!parsed.success) {
          continue;
        }
        converted.push({
          scope,
          kind: "editor",
          editor: parsed.data,
          updatedAt: parsed.data.updatedAt,
        });
      }
      for (const [scope, value] of Object.entries(
        source.state?.references ?? {},
      )) {
        if (typeof value !== "string") {
          continue;
        }
        converted.push({
          scope,
          kind: "reference",
          reference: value,
          updatedAt: Date.now(),
        });
      }
      for (const [scope, values] of Object.entries(
        source.state?.backups ?? {},
      )) {
        if (!Array.isArray(values)) {
          continue;
        }
        for (const value of values) {
          const parsed = backupSchema.safeParse(value);
          if (!parsed.success) {
            continue;
          }
          converted.push({
            scope,
            kind: "backup",
            backup: parsed.data,
            updatedAt: parsed.data.draft.updatedAt,
          });
        }
      }
      if (!source.state) return;
    }
    for (const entry of converted) {
      const receiptKey = `${migrationReceiptPrefix}${encodeURIComponent(sourceKey)}:${encodeURIComponent(entry.scope)}:${entry.kind}:${encodeURIComponent(entry.backup?.id ?? "")}`;
      const fingerprint = serializeDraft({ ...entry, updatedAt: undefined });
      if (read(receiptKey) === fingerprint) continue;
      const previous = entries(entry.scope).filter(([key, item]) => item.kind === entry.kind &&
        (item.migrationSource === sourceKey || key.includes(`:migrated:${encodeURIComponent(sourceKey)}:`)) &&
        item.backup?.id === entry.backup?.id);
      if (!previous.some(([, item]) => serializeDraft({ ...item, revision: undefined, replaces: undefined, migrationSource: undefined }) === serializeDraft(entry))) {
        const revision = createSafeId();
        const key = `${workflowDraftRecordPrefix}${encodeURIComponent(entry.scope)}:${entry.kind}:migrated:revision:${revision}`;
        const record = { ...entry, revision, migrationSource: sourceKey,
          replaces: observed(Object.fromEntries(previous.map(([key, item]) => [key, item.revision]))) };
        const value = JSON.stringify(record);
        put(key, value);
        if (read(key) !== value)
          throw new Error("Migrated draft could not be verified");
        index(key, record);
      }
      // Keep mutable sources intact. A receipt per source entry prevents an
      // unchanged, consumed scope from returning when another scope changes.
      put(receiptKey, fingerprint);
      if (read(receiptKey) !== fingerprint) throw new Error("Draft migration receipt could not be verified");
    }
  };
  const hydrate = () => {
    try {
      if (!storage.keys)
        throw new Error("Draft storage cannot enumerate records");
      const keys = storage.keys();
      records.clear();
      scopes.clear();
      for (const key of keys.filter((key) =>
        key.startsWith(workflowDraftRecordPrefix) && !key.startsWith(migrationReceiptPrefix),
      )) {
        const record = parseRecord(read(key));
        if (record) index(key, record);
      }
      for (const key of keys.filter(
        (key) =>
          key.startsWith(legacyPrefix) &&
          !key.startsWith(workflowDraftRecordPrefix),
      )) {
        const raw = read(key);
        if (raw) migrate(key, raw);
      }
      for (const scope of scopes.keys()) clean(scope);
      failed = false;
    } catch {
      failed = true;
    }
  };
  hydrate();
  return {
    hydrate,
    refreshScope,
    get failed() {
      return failed;
    },
    baseline(
      scope: string,
      kind: "editor" | "reference" = "editor",
    ): DraftBaseline {
      const latest = Object.fromEntries(
        active(scope, kind)
          .slice(-1)
          .map(([key, entry]) => [key, entry.revision]),
      );
      return observed(latest);
    },
    snapshot(scope: string) {
      const versions = active(scope, "editor");
      const currentVersion = versions.at(-1);
      const current = currentVersion?.[1].editor;
      const editors = versions.filter(
        ([key, entry]) =>
          key !== currentVersion?.[0] &&
          entry.editor &&
          restoreWorkflowDraft(entry.editor),
      );
      const distinct = new Set([current && fingerprint({ editor: current })]);
      const backups: WorkflowDraftBackup[] = [];
      for (const [, entry] of editors.reverse()) {
        const content = fingerprint(entry);
        if (!distinct.has(content)) {
          backups.push({ id: entry.revision, draft: entry.editor! });
          distinct.add(content);
        }
      }
      backups.push(
        ...active(scope, "backup").flatMap(([, entry]) =>
          entry.backup ? [entry.backup] : [],
        ),
      );
      return {
        editor: current,
        reference: active(scope, "reference").at(-1)?.[1].reference,
        backups: backups.slice(-20),
      };
    },
    scopes: () => [...scopes.keys()],
    write(
      scope: string,
      writer: string,
      kind: RecordEntry["kind"],
      content: {
        editor?: CachedDraft;
        reference?: string;
        backup?: WorkflowDraftBackup;
      },
      replaces: DraftBaseline,
    ) {
      if (failed) hydrate();
      if (failed)
        throw new Error("Draft storage has not been read successfully");
      refreshScope(scope);
      const revision = createSafeId();
      const key = `${workflowDraftRecordPrefix}${encodeURIComponent(scope)}:${kind}:${writer}:revision:${revision}`;
      const updatedAt = Math.max(
        Date.now(),
        ...entries(scope).map(([, entry]) => entry.updatedAt + 0.001),
      );
      const entry: RecordEntry = {
        scope,
        kind,
        revision,
        updatedAt,
        replaces: observed(replaces),
        ...content,
      };
      const value = JSON.stringify(entry);
      put(key, value);
      index(key, entry);
      clean(scope);
      return { key, revision: entry.revision, replaces: observed(entry.replaces) };
    },
    subscribe(listener: (scope?: string) => void) {
      return storage.subscribe?.((key) => {
        try {
          if (!key.startsWith(legacyPrefix)) return;
          if (!key.startsWith(workflowDraftRecordPrefix) || key.startsWith(migrationReceiptPrefix)) {
            hydrate();
            listener();
            return;
          }
          const previous = records.get(key);
          const current = parseRecord(read(key));
          if (current) index(key, current);
          else forget(key);
          listener(current?.scope ?? previous?.scope);
        } catch {
          failed = true;
          listener();
        }
      });
    },
  };
}
