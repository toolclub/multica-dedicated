"use client";

import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, Loader2, Upload } from "@multica/ui/icons";
import { ApiError } from "@multica/core/api/client";
import { createSafeId } from "@multica/core/utils";
import {
  agentMemoryApi,
  agentMemoryKeys,
  existingDocumentMemory,
  memoryDocumentBatchLimit,
  memoryDocumentByteLimit,
  memoryDocumentInput,
  memoryImportFailure,
  memoryInScope,
  parseMemoryDocument,
  type MemoryDocument,
  type MemoryScope,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@multica/ui/components/ui/dialog";
import { useT } from "../../i18n";

type ImportRow = {
  document: MemoryDocument;
  requestId: string;
  selected: boolean;
  duplicate: boolean;
  state: "ready" | "saving" | "saved" | "existing" | "failed" | "uncertain" | "closed";
  error?: string;
};
type Props = {
  userId: string;
  wsId: string;
  scope: MemoryScope;
  existingTitles: string[];
  onImported?: (id: string) => void;
};

export function MemoryDocumentImport(props: Props) {
  return <MemoryDocumentImportContent key={`${props.userId}:${props.wsId}:${props.scope.agentId ?? props.scope.listingId}`} {...props} />;
}

function MemoryDocumentImportContent({ userId, wsId, scope, existingTitles, onImported }: Props) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [rows, setRows] = useState<ImportRow[]>([]);
  const [errors, setErrors] = useState<string[]>([]);
  const [reading, setReading] = useState(false);
  const busy = useRef(false);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);

  const patchRow = (filename: string, update: Partial<ImportRow>) => {
    if (alive.current) setRows((old) => old.map((row) => row.document.filename === filename ? { ...row, ...update } : row));
  };
  const errorLabel = (error: unknown) => {
    const message = error instanceof Error ? error.message : "";
    if (message.includes("private_content_detected")) return t(($) => $.plaza.memory_manager.private_content);
    if (message.includes("memory_storage_budget_exceeded")) return t(($) => $.plaza.memory_manager.storage_budget);
    if (message.includes("memory_active_limit_exceeded")) return t(($) => $.plaza.memory_manager.active_limit);
    if (message.includes("memory_library_limit_exceeded")) return t(($) => $.plaza.memory_manager.library_limit);
    if (message.includes("memory_limit_exceeded")) return t(($) => $.plaza.memory_manager.limit);
    return t(($) => $.plaza.memory_import.failed);
  };

  const ingest = async (files: File[]) => {
    if (busy.current) return;
    if (rows.length + files.length > memoryDocumentBatchLimit) {
      setErrors([t(($) => $.plaza.memory_import.batch_limit)]);
      return;
    }
    busy.current = true;
    setReading(true);
    setErrors([]);
    const next: ImportRow[] = [];
    const issues: string[] = [];
    const names = new Set(rows.map((row) => row.document.filename));
    const titles = new Set([...existingTitles, ...rows.map((row) => row.document.title)]);
    try {
      for (const file of files) {
        if (!alive.current) break;
        if (names.has(file.name)) {
          issues.push(`${file.name}: ${t(($) => $.plaza.memory_import.duplicate_file)}`);
          continue;
        }
        if (file.size > memoryDocumentByteLimit) {
          issues.push(`${file.name}: ${t(($) => $.plaza.memory_import.too_large)}`);
          continue;
        }
        try {
          const result = parseMemoryDocument(file.name, new Uint8Array(await file.arrayBuffer()));
          if (result.error) {
            issues.push(`${file.name}: ${t(($) => $.plaza.memory_import[result.error])}`);
            continue;
          }
          const duplicate = titles.has(result.document.title);
          next.push({ document: result.document, requestId: createSafeId(), selected: !duplicate, duplicate, state: "ready" });
          names.add(file.name);
          titles.add(result.document.title);
        } catch {
          issues.push(`${file.name}: ${t(($) => $.plaza.memory_import.read_failed)}`);
        }
      }
      if (alive.current) {
        setRows((old) => [...old, ...next]);
        setErrors(issues);
      }
    } finally {
      busy.current = false;
      if (alive.current) setReading(false);
    }
  };

  const importDocuments = useMutation({
    mutationFn: async (retryUnconfirmed: boolean) => {
      if (busy.current) return;
      busy.current = true;
      let importedId: string | undefined;
      try {
        // Refresh scope access and detect duplicate documents before new imports.
        const current = await agentMemoryApi.list(wsId, scope);
        if (!alive.current) return;
        if (!current.canManage) throw new Error("memory_import_access_changed");
        const candidates = rows.filter((row) => retryUnconfirmed
          ? row.state === "uncertain"
          : row.selected && (row.state === "ready" || row.state === "failed"));
        for (const row of candidates) {
          if (!alive.current) break;
          // Only the original request can resolve an unacknowledged write.
          // An equal title/body could be from another import, or could have been edited since.
          if (row.state !== "uncertain") {
            const matching = existingDocumentMemory(current.items, scope, row.document);
            if (matching) {
              patchRow(row.document.filename, { state: "existing", selected: false, error: undefined });
              importedId = matching.id;
              continue;
            }
            const titleExists = current.items.some((item) => memoryInScope(item, scope) && item.title === row.document.title);
            if (titleExists && !row.duplicate) {
              patchRow(row.document.filename, { duplicate: true, selected: false, state: "ready" });
              continue;
            }
          }
          patchRow(row.document.filename, { state: "saving", error: undefined });
          try {
            const memory = await agentMemoryApi.create(wsId, scope, memoryDocumentInput(row.document), row.requestId);
            current.items.push(memory);
            importedId = memory.id;
            patchRow(row.document.filename, { state: "saved", selected: false });
          } catch (error) {
            if (error instanceof ApiError && error.status === 409) {
              const code = error.body && typeof error.body === "object" && "code" in error.body
                ? error.body.code : undefined;
              if (code === "memory_import_removed" || code === "memory_request_conflict") {
                patchRow(row.document.filename, {
                  state: "closed",
                  selected: false,
                  error: code === "memory_import_removed"
                    ? t(($) => $.plaza.memory_import.import_removed)
                    : t(($) => $.plaza.memory_import.request_conflict),
                });
                continue;
              }
            }
            const failure = memoryImportFailure(error);
            const state = row.state === "uncertain" ? "uncertain" : failure;
            patchRow(row.document.filename, { state, error: failure === "failed" ? errorLabel(error) : undefined });
          }
        }
      } finally {
        busy.current = false;
        await client.invalidateQueries({ queryKey: agentMemoryKeys.all(userId, wsId) });
        if (alive.current && importedId) onImported?.(importedId);
      }
    },
  });
  const pending = reading || importDocuments.isPending;
  const eligible = rows.some((row) => row.selected && ["ready", "failed"].includes(row.state));
  const uncertain = rows.some((row) => row.state === "uncertain");

  return <Dialog open={open} onOpenChange={(value) => {
    if (pending || busy.current) return;
    setOpen(value);
    importDocuments.reset();
  }}>
    <DialogTrigger render={<Button variant="outline" size="sm" />}>
      <Upload className="size-4" />{t(($) => $.plaza.memory_import.upload)}
    </DialogTrigger>
    <DialogContent className="max-h-[90%] overflow-y-auto sm:max-w-2xl">
      <DialogHeader>
        <DialogTitle>{t(($) => $.plaza.memory_import.title)}</DialogTitle>
        <DialogDescription>{scope.listingId ? t(($) => $.plaza.memory_import.public_target) : t(($) => $.plaza.memory_import.private_target)}</DialogDescription>
      </DialogHeader>
      <div className="space-y-4" aria-busy={pending}>
        <div className="rounded-lg border border-dashed border-border bg-muted/20 p-5" onDragOver={(event) => { event.preventDefault(); }} onDrop={(event) => {
          event.preventDefault();
          void ingest(Array.from(event.dataTransfer.files));
        }}>
          <label className="space-y-2 text-body font-medium">
            <span>{t(($) => $.plaza.memory_import.choose)}</span>
            <Input type="file" multiple accept=".md,.markdown,.txt" disabled={pending} onChange={(event) => {
              const files = Array.from(event.target.files ?? []);
              event.target.value = "";
              void ingest(files);
            }} />
          </label>
          <p className="mt-2 text-caption text-muted-foreground">{t(($) => $.plaza.memory_import.format)}</p>
        </div>
        {reading && <p role="status" className="flex items-center gap-2 text-body"><Loader2 className="size-4 animate-spin motion-reduce:animate-none" />{t(($) => $.plaza.memory_import.reading)}</p>}
        {errors.length > 0 && <ul role="alert" className="space-y-1 text-caption text-destructive">{errors.map((error, i) => <li key={i} className="break-words">{error}</li>)}</ul>}
        <div className="divide-y divide-border">{rows.map((row) => <div key={row.document.filename} className="space-y-2 py-3">
          <label className="flex items-start gap-2 text-body">
            <Checkbox className="mt-1" checked={row.selected} disabled={pending || !["ready", "failed"].includes(row.state)} onCheckedChange={checked => {
              patchRow(row.document.filename, { selected: checked });
            }} />
            <span className="min-w-0 flex-1 break-words"><span className="font-medium">{row.document.title}</span>{" "}<span className="ml-2 text-caption text-muted-foreground">{row.document.filename}</span></span>
            {row.state === "saved" || row.state === "existing" ? <Check className="size-4 shrink-0" /> : null}
          </label>
          {row.duplicate && row.state === "ready" && <p className="text-caption text-muted-foreground">{t(($) => $.plaza.memory_import.duplicate_title)}</p>}
          <p role="status" className="text-caption text-muted-foreground">{row.state === "saved" ? t(($) => $.plaza.memory_import.saved) : row.state === "existing" ? t(($) => $.plaza.memory_import.existing) : row.state === "uncertain" ? t(($) => $.plaza.memory_import.uncertain) : row.state === "saving" ? t(($) => $.plaza.memory_import.saving) : null}</p>
          {row.error && <p role="alert" className="text-caption text-destructive">{row.error}</p>}
          <details className="pl-5"><summary className="cursor-pointer text-caption text-muted-foreground">{t(($) => $.plaza.memory_import.preview)}</summary><pre className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-md bg-muted/30 p-3 text-caption">{row.document.content}</pre></details>
          {["ready", "failed", "closed"].includes(row.state) && <Button variant="ghost" size="sm" disabled={pending} onClick={() => {
            setRows((current) => current.filter((item) => item.document.filename !== row.document.filename));
          }}>{t(($) => $.plaza.memory_import.remove_from_batch)}</Button>}
        </div>)}</div>
        {importDocuments.error && <p role="alert" className="text-caption text-destructive">{t(($) => $.plaza.memory_import.check_failed)}</p>}
      </div>
      <DialogFooter className="sticky bottom-0 bg-background pt-3">
        <Button variant="outline" disabled={pending} onClick={() => setOpen(false)}>{t(($) => $.plaza.memory_import.close)}</Button>
        {rows.some((row) => ["saved", "existing"].includes(row.state)) && <Button variant="ghost" disabled={pending} onClick={() => {
          setRows((current) => current.filter((row) => !["saved", "existing"].includes(row.state)));
        }}>{t(($) => $.plaza.memory_import.clear_completed)}</Button>}
        {uncertain && <Button variant="outline" disabled={pending} onClick={() => importDocuments.mutate(true)}>{t(($) => $.plaza.memory_import.retry_unconfirmed)}</Button>}
        <Button disabled={pending || !eligible} aria-busy={pending} onClick={() => importDocuments.mutate(false)}>
          {pending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />}{t(($) => $.plaza.memory_import.confirm)}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>;
}
