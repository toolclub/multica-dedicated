"use client";

import { useState, type ReactNode } from "react";
import {
  ArrowLeft,
  ChevronRight,
  Folder,
  CheckCircle2,
  CircleAlert,
  Circle,
  Loader2,
} from "@multica/ui/icons";
import type { AgentRuntime } from "@multica/core/types";
import type {
  PlazaInstallation,
  PlazaOperation,
} from "@multica/core/seeyon/agents";
import { runtimeDisplayLabel } from "@multica/core/runtimes";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

type RecordRuntime = Pick<
  AgentRuntime,
  "id" | "name" | "custom_name" | "provider"
>;

function groups<T>(items: T[], runtimeId: (item: T) => string) {
  const result = new Map<string, T[]>();
  for (const item of items) {
    const id = runtimeId(item);
    const entries = result.get(id) ?? [];
    entries.push(item);
    result.set(id, entries);
  }
  return [...result.entries()];
}
function timestamp(value?: string) {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? "—"
    : date.toLocaleString(undefined, {
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      });
}
function RuntimeGroup({
  runtime,
  count,
  children,
}: {
  runtime?: RecordRuntime;
  count: number;
  children: ReactNode;
}) {
  const { t } = useT("agents");
  return (
    <details open className="group/runtime">
      <summary className="flex cursor-pointer list-none items-center gap-2 py-3 text-body font-medium [&::-webkit-details-marker]:hidden">
        <ChevronRight className="size-3.5 shrink-0 transition-transform group-open/runtime:rotate-90" />
        <Folder className="size-4 shrink-0 text-muted-foreground" />
        <span className="min-w-0 break-words">
          {runtime
            ? runtimeDisplayLabel(runtime)
            : t(($) => $.plaza.records.unavailable_runtime)}
        </span>
        <span className="ml-auto text-caption tabular-nums text-muted-foreground">
          {count}
        </span>
      </summary>
      {children}
    </details>
  );
}
export function OperationStatusLabel({ state }: { state: string }) {
  const { t } = useT("agents");
  const known = [
    "pending",
    "running",
    "awaiting_review",
    "installed",
    "completed",
    "published",
    "failed",
    "cancelled",
  ];
  return (
    <>
      {known.includes(state)
        ? t(($) => $.plaza.status[state as keyof typeof $.plaza.status])
        : t(($) => $.plaza.unknown_state)}
    </>
  );
}

export function RecordStatus({ state }: { state: string }) {
  const busy = state === "pending" || state === "running";
  const failed = state === "failed";
  const Icon = busy
    ? Loader2
    : failed
      ? CircleAlert
      : state === "completed" || state === "published"
        ? CheckCircle2
        : Circle;
  return (
    <span
      className={`inline-flex items-center gap-1.5 whitespace-nowrap text-caption ${failed ? "text-destructive" : "text-muted-foreground"}`}
    >
      <Icon className={`size-3.5 ${busy ? "animate-spin motion-reduce:animate-none" : ""}`} />
      <OperationStatusLabel state={state} />
    </span>
  );
}
export function OperationNavigation({
  operations,
  runtimes,
  activeId,
  onOperation,
}: {
  operations: PlazaOperation[];
  runtimes: RecordRuntime[];
  activeId: string;
  onOperation: (id: string) => void;
}) {
  return (
    <div className="space-y-1">
      {groups(operations, (op) => op.selection.runtimeId).map(([id, items]) => (
        <RuntimeGroup
          key={id}
          runtime={runtimes.find((r) => r.id === id)}
          count={items.length}
        >
          <div className="ml-2 space-y-1 border-l border-border pl-2">
            {items.map((op) => (
              <button
                key={op.id}
                type="button"
                aria-current={op.id === activeId ? "true" : undefined}
                onClick={() => onOperation(op.id)}
                className={`w-full rounded-md px-2 py-2 text-left ${op.id === activeId ? "bg-accent text-accent-foreground hover:bg-accent" : "hover:bg-muted"}`}
              >
                <span className="block truncate text-body font-medium">
                  {op.selection.name}
                </span>
                <span className="mt-1 flex flex-wrap items-center justify-between gap-1">
                  <RecordStatus state={op.state} />
                  <time
                    className="text-caption text-muted-foreground"
                    dateTime={op.createdAt}
                  >
                    {timestamp(op.createdAt)}
                  </time>
                </span>
              </button>
            ))}
          </div>
        </RuntimeGroup>
      ))}
    </div>
  );
}
export function RuntimeRecords({
  mode,
  installations,
  operations,
  runtimes,
  onOperation,
}: {
  mode: "installed" | "operations";
  installations: PlazaInstallation[];
  operations: PlazaOperation[];
  runtimes: RecordRuntime[];
  userId: string;
  wsId: string;
  onOperation: (id: string) => void;
}) {
  const { t } = useT("agents");
  const paths = useWorkspacePaths();
  const [selectedId, setSelectedId] = useState("");
  const selected = installations.find((i) => i.agentId === selectedId);
  if (mode === "installed" && selected) {
    const runtime = runtimes.find((r) => r.id === selected.runtimeId);
    return (
      <section className="space-y-5">
        <Button variant="ghost" onClick={() => setSelectedId("")}>
          <ArrowLeft className="size-4" />
          {t(($) => $.plaza.records.back)}
        </Button>
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-title-lg font-semibold">{selected.name}</h2>
          <AppLink
            href={`${paths.agentDetail(selected.agentId)}?view=inventory`}
            className="text-body underline underline-offset-4"
          >
            {t(($) => $.plaza.catalog.open_agent)}
          </AppLink>
        </div>
        <div className="space-y-5">
          <p className="text-caption text-muted-foreground">
            {t(($) => $.plaza.memory_manager.readonly_facts)}
          </p>
          <dl className="grid gap-x-8 gap-y-4 rounded-lg bg-muted/30 p-4 text-body sm:grid-cols-2">
            <div>
              <dt className="text-caption text-muted-foreground">
                {t(($) => $.plaza.records.runtime)}
              </dt>
              <dd className="mt-1 break-words">
                {runtime
                  ? runtimeDisplayLabel(runtime)
                  : t(($) => $.plaza.records.unavailable_runtime)}
              </dd>
            </div>
            <div>
              <dt className="text-caption text-muted-foreground">
                {t(($) => $.plaza.catalog.version)}
              </dt>
              <dd className="mt-1">{selected.version}</dd>
            </div>
            <div className="sm:col-span-2">
              <dt className="text-caption text-muted-foreground">
                {t(($) => $.plaza.root)}
              </dt>
              <dd className="mt-1 break-all font-mono text-caption">
                {selected.localRoot}
              </dd>
            </div>
          </dl>
        </div>
        <div className="space-y-2">
          <h3 className="text-title-sm font-medium">
            {t(($) => $.plaza.records.related)}
          </h3>
          {operations
            .filter(
              (op) =>
                op.agentId === selected.agentId ||
                op.id === selected.operationId,
            )
            .map((op) => (
              <button
                key={op.id}
                type="button"
                className="flex w-full flex-wrap items-center justify-between gap-3 rounded-md px-3 py-3 text-left hover:bg-muted"
                onClick={() => onOperation(op.id)}
              >
                <span className="text-body">{timestamp(op.createdAt)}</span>
                <RecordStatus state={op.state} />
                <ChevronRight className="size-4 text-muted-foreground" />
              </button>
            ))}
          <Button
            variant="outline"
            onClick={() => onOperation(selected.operationId)}
          >
            {t(($) => $.plaza.view)}
          </Button>
        </div>
      </section>
    );
  }
  if (mode === "installed")
    return (
      <section className="space-y-3">
        {groups(installations, (i) => i.runtimeId).map(([id, items]) => (
          <RuntimeGroup
            key={id}
            runtime={runtimes.find((r) => r.id === id)}
            count={items.length}
          >
            <div className="overflow-hidden rounded-lg border border-border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t(($) => $.plaza.name)}</TableHead>
                    <TableHead>{t(($) => $.plaza.catalog.version)}</TableHead>
                    <TableHead className="hidden lg:table-cell">
                      {t(($) => $.plaza.root)}
                    </TableHead>
                    <TableHead>{t(($) => $.plaza.records.updated)}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {items.map((i) => (
                    <TableRow key={i.agentId}>
                      <TableCell className="min-w-44">
                        <button
                          className="text-left font-medium hover:underline"
                          type="button"
                          onClick={() => setSelectedId(i.agentId)}
                        >
                          {i.name}
                        </button>
                        <span
                          className="mt-1 block max-w-72 truncate text-caption text-muted-foreground lg:hidden"
                          title={i.localRoot}
                        >
                          {i.localRoot}
                        </span>
                      </TableCell>
                      <TableCell className="text-muted-foreground">
                        {i.version}
                      </TableCell>
                      <TableCell
                        className="hidden max-w-80 truncate font-mono text-caption text-muted-foreground lg:table-cell"
                        title={i.localRoot}
                      >
                        {i.localRoot}
                      </TableCell>
                      <TableCell className="whitespace-nowrap text-caption text-muted-foreground">
                        {timestamp(
                          operations.find((op) => op.id === i.operationId)
                            ?.updatedAt,
                        )}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          </RuntimeGroup>
        ))}
        {installations.length === 0 && (
          <p className="py-10 text-center text-body text-muted-foreground">
            {t(($) => $.plaza.catalog.no_installations)}
          </p>
        )}
      </section>
    );
  return (
    <section className="space-y-3">
      {groups(operations, (op) => op.selection.runtimeId).map(([id, items]) => (
        <RuntimeGroup
          key={id}
          runtime={runtimes.find((r) => r.id === id)}
          count={items.length}
        >
          <div className="overflow-hidden rounded-lg border border-border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t(($) => $.plaza.name)}</TableHead>
                  <TableHead>{t(($) => $.plaza.records.kind)}</TableHead>
                  <TableHead>{t(($) => $.plaza.records.status)}</TableHead>
                  <TableHead className="hidden sm:table-cell">
                    {t(($) => $.plaza.records.created)}
                  </TableHead>
                  <TableHead>
                    <span className="sr-only">{t(($) => $.plaza.view)}</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {items.map((op) => (
                  <TableRow key={op.id}>
                    <TableCell className="min-w-44 font-medium">
                      {op.selection.name}
                      <span
                        className="mt-1 block max-w-72 truncate font-normal text-caption text-muted-foreground"
                        title={op.selection.localRoot}
                      >
                        {op.selection.localRoot}
                      </span>
                    </TableCell>
                    <TableCell className="whitespace-nowrap text-caption text-muted-foreground">
                      {op.kind === "export"
                        ? t(($) => $.plaza.records.export)
                        : op.kind === "install"
                          ? t(($) => $.plaza.records.install)
                          : t(($) => $.plaza.catalog.unknown)}
                    </TableCell>
                    <TableCell>
                      <RecordStatus state={op.state} />
                    </TableCell>
                    <TableCell className="hidden whitespace-nowrap text-caption text-muted-foreground sm:table-cell">
                      {timestamp(op.createdAt)}
                    </TableCell>
                    <TableCell className="text-right">
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => onOperation(op.id)}
                      >
                        {t(($) => $.plaza.view)}
                        <ChevronRight className="size-3.5" />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        </RuntimeGroup>
      ))}
      {operations.length === 0 && (
        <p className="py-10 text-center text-body text-muted-foreground">
          {t(($) => $.plaza.no_operations)}
        </p>
      )}
    </section>
  );
}
