"use client";

import { useCallback, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, ChevronRight, Plus, Search, X } from "@multica/ui/icons";
import type { Agent, AgentRuntime } from "@multica/core/types";
import { agentAppsOptions, appCatalogOptions, type AppDefinition } from "@multica/core/seeyon/agentapps";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from "@multica/ui/components/ui/dialog";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { AppIcon } from "./app-icon";
import { AppLoading, AppStatusLabel } from "./app-status";
import { ApplicationDetails } from "./application-details";

export function AgentAppsPanel({ agent, runtime, wsId, canEdit, compact = false }: {
  agent: Agent; runtime: AgentRuntime | null; wsId: string; canEdit: boolean; compact?: boolean;
}) {
  const { t } = useT("agents");
  const [open, setOpen] = useState(false);
  const [selected, setSelected] = useState<AppDefinition | null>(null);
  const [search, setSearch] = useState("");
  const [category, setCategory] = useState("");
  const [operations, setOperations] = useState<Record<string, string>>({});
  const operationKey = `${agent.id}:${runtime?.id ?? ""}:${runtime?.provider ?? ""}:${agent.owner_id ?? ""}:${selected?.id ?? ""}`;
  const operationStarted = useCallback((id: string) => setOperations((current) => {
    const next = { ...current };
    if (id) next[operationKey] = id;
    else delete next[operationKey];
    return next;
  }), [operationKey]);
  const query = useQuery(agentAppsOptions(wsId, agent.id, runtime ? `${runtime.id}:${runtime.provider}` : ""));
  const catalog = useQuery({ ...appCatalogOptions(wsId), enabled: open && !!wsId });
  const installed = (query.data?.items ?? []).filter((item) => item.installed);
  const categories = [...new Set((catalog.data?.items ?? []).map((item) => item.category).filter(Boolean))];
  const appCategories = { design: t(($) => $.agent_apps.design), productivity: t(($) => $.agent_apps.productivity), development: t(($) => $.agent_apps.development), communication: t(($) => $.agent_apps.communication) };
  const categoryLabel = (value: string) => Object.hasOwn(appCategories, value) ? appCategories[value as keyof typeof appCategories] : value;
  const matches = (catalog.data?.items ?? []).filter((item) => (!category || item.category === category) && `${item.name} ${item.description} ${item.skills.join(" ")}`.toLocaleLowerCase().includes(search.toLocaleLowerCase()));

  return <Dialog open={open} onOpenChange={setOpen}>
    <div className="space-y-5">
      <div className={cn("flex items-center gap-3", compact ? "justify-end" : "justify-between")}>
        {!compact && <p className="text-caption text-muted-foreground">{t(($) => $.agent_apps.scope)}</p>}
        <DialogTrigger render={<Button size="sm" variant="outline" />} onClick={() => { setSelected(null); setSearch(""); setCategory(""); }}>
          <Plus aria-hidden="true" />{t(($) => $.agent_apps.add)}
        </DialogTrigger>
      </div>
      {query.isPending ? <AppLoading /> : query.isError ? <div role="alert" className="space-y-2"><p className="text-caption text-destructive">{t(($) => $.agent_apps.load_failed)}</p><Button size="sm" variant="outline" onClick={() => void query.refetch()}>{t(($) => $.agent_apps.retry)}</Button></div> : installed.length === 0 ? compact ? null :
        <div className={cn("rounded-xl border border-dashed border-surface-border px-5 text-center text-body text-muted-foreground", compact ? "py-5" : "py-10")}>{t(($) => $.agent_apps.empty)}</div> :
        <div className={cn("grid gap-3", !compact && "sm:grid-cols-2")}>{installed.map((app) => <DialogTrigger key={app.definition.id} render={<button type="button" />} onClick={() => setSelected(app.definition)} className="flex min-w-0 items-center gap-3 rounded-xl border border-surface-border p-4 text-left transition-colors hover:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <AppIcon icon={app.definition.icon || app.definition.id} name={app.definition.name} className={compact ? "size-10 rounded-xl [&_svg]:h-7 [&_svg]:w-5" : undefined} />
          <span className="min-w-0 flex-1"><span className="block truncate text-body font-medium">{app.definition.name}</span><AppStatusLabel status={app.status} reason={app.reason} /></span><ChevronRight aria-hidden="true" className="size-4 text-muted-foreground" />
        </DialogTrigger>)}</div>}
    </div>
    <DialogContent showCloseButton={false} className="flex h-[min(850px,calc(100%-2rem))] max-h-[calc(100%-2rem)] flex-col gap-0 overflow-hidden rounded-2xl p-0 sm:max-w-[960px]">
      <div className="flex h-16 shrink-0 items-center justify-between gap-3 border-b border-surface-border px-4 sm:px-6">
        {selected ? <Button variant="ghost" size="icon-sm" aria-label={t(($) => $.agent_apps.back)} onClick={() => setSelected(null)}><ArrowLeft /></Button> : <span className="size-7" />}
        <DialogTitle className="min-w-0 truncate text-title-sm">{selected?.name ?? t(($) => $.agent_apps.catalog_title, { agent: agent.name })}</DialogTitle>
        <DialogClose render={<Button variant="ghost" size="icon-sm" aria-label={t(($) => $.agent_apps.close)} />}><X /></DialogClose>
      </div>
      {selected ? <ApplicationDetails key={`${agent.id}:${selected.id}:${runtime?.id ?? ""}:${runtime?.provider ?? ""}:${agent.owner_id ?? ""}`} definition={selected} agent={agent} runtime={runtime} wsId={wsId} canEdit={canEdit} operationId={operations[operationKey] ?? ""} onOperationStarted={operationStarted} onBack={() => setSelected(null)} /> :
        <div className="min-h-0 flex-1 overflow-y-auto p-5 sm:p-8">
          <DialogDescription className="mb-5 text-caption text-muted-foreground">{t(($) => $.agent_apps.scope)}</DialogDescription>
          <div className="relative"><Search aria-hidden="true" className="pointer-events-none absolute left-4 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" /><Input aria-label={t(($) => $.agent_apps.search)} value={search} onChange={(event) => setSearch(event.target.value)} placeholder={t(($) => $.agent_apps.search)} className="h-11 rounded-full pl-11" /></div>
          <div role="group" aria-label={t(($) => $.agent_apps.category)} className="my-5 flex flex-wrap gap-2">
            {["", ...categories].map((value) => <Button key={value} variant={category === value ? "default" : "secondary"} size="sm" aria-pressed={category === value} onClick={() => setCategory(value)}>{value ? categoryLabel(value) : t(($) => $.agent_apps.all)}</Button>)}
          </div>
          {catalog.isPending ? <AppLoading /> : catalog.isError ? <p role="alert" className="text-caption text-destructive">{t(($) => $.agent_apps.load_failed)}</p> : matches.length === 0 ? <p className="py-10 text-center text-body text-muted-foreground">{t(($) => $.agent_apps.no_results)}</p> :
            <div className="grid gap-x-8 gap-y-3 sm:grid-cols-2">{matches.map((definition) => {
              const app = query.data?.items.find((item) => item.definition.id === definition.id);
              return <button key={definition.id} type="button" onClick={() => setSelected(definition)} className="flex min-w-0 items-center gap-4 rounded-xl p-3 text-left transition-colors hover:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                <AppIcon icon={definition.icon || definition.id} name={definition.name} />
                <span className="min-w-0 flex-1 truncate text-body font-medium">{definition.name}</span>
                {app?.installed ? <AppStatusLabel status={app.status} reason={app.reason} /> : <span className={cn("rounded-full bg-surface-hover px-5 py-1.5 text-caption font-medium")}>{t(($) => $.agent_apps.connect)}</span>}
              </button>;
            })}</div>}
        </div>}
    </DialogContent>
  </Dialog>;
}
