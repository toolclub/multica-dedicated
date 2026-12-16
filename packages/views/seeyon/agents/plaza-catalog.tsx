"use client";

import { useCallback, useEffect, useState } from "react";
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import {
  ArrowLeft,
  ArrowUpRight,
  Bot,
  Code2,
  Compass,
  Search,
  Users,
  Workflow,
} from "@multica/ui/icons";
import {
  plazaApi,
  plazaKeys,
  plazaRoles,
  plazaRolesOptions,
  customPlazaRolePrefix,
  normalizePlazaRole,
  type PlazaListing,
  type PlazaInstallation,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";
import { CapabilityTree } from "./capability-tree";
import { MemoryNotebook } from "./memory-notebook";
import { PlazaRoleBadge, PlazaRolePicker, usePlazaRoleLabel } from "./plaza-role";
import {
  Tabs,
  TabsList,
  TabsTrigger,
  TabsContent,
} from "@multica/ui/components/ui/tabs";

export function PlazaCatalog({
  wsId,
  userId,
  installations,
  onInstall,
  onPublish,
  onWithdraw,
  onDirtyChange,
  onBusyChange,
}: {
  wsId: string;
  userId: string;
  installations: PlazaInstallation[];
  onInstall: (l: PlazaListing, agentId?: string) => void;
  onPublish: (l: PlazaListing) => void;
  onWithdraw: (l: PlazaListing) => void;
  onDirtyChange?: (dirty: boolean) => void;
  onBusyChange?: (busy: boolean) => void;
}) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const roleLabel = usePlazaRoleLabel();
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [role, setRole] = useState("");
  const [author, setAuthor] = useState("");
  const [view, setView] = useState<"agents" | "people">("agents");
  const [selected, setSelected] = useState<PlazaListing | null>(null);
  const [detailTab, setDetailTab] = useState("overview");
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState(false);
  const [roleDraft, setRoleDraft] = useState<string | null>(null);
  const handleDirty = useCallback(
    (value: boolean) => {
      setDirty(value);
      onDirtyChange?.(value);
    },
    [onDirtyChange],
  );
  const handleBusy = useCallback(
    (value: boolean) => {
      setBusy(value);
      onBusyChange?.(value);
    },
    [onBusyChange],
  );
  function openListing(listing: PlazaListing) {
    setDetailTab("overview");
    setSelected(listing);
  }
  useEffect(() => {
    const timer = setTimeout(() => setQuery(search.trim()), 250);
    return () => clearTimeout(timer);
  }, [search]);
  const listings = useInfiniteQuery({
    queryKey: [
      "seeyon-agent-plaza",
      wsId,
      userId,
      "listings",
      "catalog",
      query,
      role,
      author,
    ],
    initialPageParam: "",
    queryFn: ({ pageParam }) =>
      plazaApi.list(query, wsId, { role, author, cursor: pageParam }),
    getNextPageParam: (last) => last.nextCursor || undefined,
  });
  const roleOptions = useQuery(plazaRolesOptions(userId, wsId));
  const customRoles = roleOptions.data ?? [];
  const saveRole = useMutation({
    mutationFn: ({ id, value }: { id: string; value: string }) =>
      plazaApi.updateRole(id, value, wsId),
    onSuccess: (value, { id }) => {
      setSelected((item) => (item?.id === id ? { ...item, role: value } : item));
      setRoleDraft(null);
      handleDirty(false);
      void client.invalidateQueries({ queryKey: plazaKeys.listings(userId, wsId) });
    },
    onSettled: () => handleBusy(false),
  });
  const items = listings.data?.pages.flatMap((p) => p.items) ?? [];
  const installationsFor = (l: PlazaListing) =>
    installations.filter((i) => i.listingId === l.id && i.workspaceId === wsId);
  const cards = (entries: PlazaListing[]) => (
    <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
      {entries.map((item) => (
        <article
          key={item.id}
          className="group flex min-w-0 flex-col rounded-2xl border border-border/70 bg-background p-5 transition-shadow hover:shadow-menu"
        >
          <div className="mb-5 flex items-start justify-between">
            <div className="flex size-11 items-center justify-center rounded-xl bg-brand/10 text-brand">
              {normalizePlazaRole(item.role) === "development" ? (
                <Code2 className="size-5" />
              ) : normalizePlazaRole(item.role) === "product" ? (
                <Compass className="size-5" />
              ) : (
                <Workflow className="size-5" />
              )}
            </div>
          </div>
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
            <button
              type="button"
              className="max-w-full break-words text-left text-title-sm font-semibold hover:underline"
              onClick={() => openListing(item)}
            >
              {item.name}
            </button>
            <PlazaRoleBadge role={item.role} />
          </div>
          <button
            type="button"
            className="mt-1 w-fit text-caption text-muted-foreground hover:text-foreground"
            onClick={() => {
              setAuthor(item.ownerId);
              setSearch("");
            }}
          >
            {item.author}
          </button>
          <p className="mb-6 mt-3 line-clamp-3 text-body text-muted-foreground">
            {item.description}
          </p>
          <div className="mt-auto flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-4">
            <span className="text-caption text-muted-foreground">
              {`v${item.version}`} · {item.fileCount}{" "}
              {t(($) => $.plaza.catalog.files)}
            </span>
            <Button variant="outline" size="sm" onClick={() => onInstall(item)}>
              {t(($) => $.plaza.install)}
            </Button>
            <Button variant="ghost" size="sm" onClick={() => openListing(item)}>
              {t(($) => $.plaza.catalog.details)}
              <ArrowUpRight className="size-4" />
            </Button>
          </div>
        </article>
      ))}
    </div>
  );
  if (selected) {
    const selectedRole = selected.role.startsWith(customPlazaRolePrefix)
      ? selected.role
      : normalizePlazaRole(selected.role);
    return (
      <section className="space-y-6">
        <Button
          variant="ghost"
          disabled={dirty || busy}
          onClick={() => setSelected(null)}
        >
          <ArrowLeft className="size-4" />
          {t(($) => $.plaza.catalog.back)}
        </Button>
        <header className="flex flex-wrap items-start justify-between gap-5">
          <div className="flex min-w-0 gap-4">
            <div className="flex size-14 shrink-0 items-center justify-center rounded-2xl bg-muted">
              <Bot className="size-7" />
            </div>
            <div className="min-w-0">
              <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                <h2 className="break-words text-title-lg font-semibold">
                  {selected.name}
                </h2>
                {selected.canPublish && detailTab === "overview" ? (
                  <PlazaRolePicker
                    compact
                    value={roleDraft ?? selectedRole}
                    roles={customRoles}
                    disabled={saveRole.isPending}
                    onChange={(value) => {
                      const changed = value !== selectedRole;
                      saveRole.reset();
                      setRoleDraft(changed ? value : null);
                      handleDirty(changed);
                    }}
                  />
                ) : (
                  <PlazaRoleBadge role={selected.role} />
                )}
                {roleDraft !== null && (
                  <>
                    <Button
                      size="sm"
                      aria-busy={saveRole.isPending}
                      disabled={saveRole.isPending}
                      onClick={() => {
                        handleBusy(true);
                        saveRole.mutate({ id: selected.id, value: roleDraft });
                      }}
                    >
                      {t(($) => $.plaza.memory_manager.save)}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={saveRole.isPending}
                      onClick={() => {
                        saveRole.reset();
                        setRoleDraft(null);
                        handleDirty(false);
                      }}
                    >
                      {t(($) => $.plaza.memory_manager.cancel)}
                    </Button>
                  </>
                )}
              </div>
              {saveRole.isError && (
                <p role="alert" className="mt-2 text-caption text-destructive">
                  {t(($) => $.plaza.role_tags.save_failed)}
                </p>
              )}
              <p className="mt-1 text-caption text-muted-foreground">
                {selected.author} · {`v${selected.version}`}
              </p>
              <p className="mt-3 max-w-xl text-body text-muted-foreground">
                {selected.description}
              </p>
            </div>
          </div>
          <Button disabled={dirty || busy} onClick={() => onInstall(selected)}>
            {t(($) => $.plaza.install)}
          </Button>
        </header>
        <Tabs
          key={selected.id}
          value={detailTab}
          onValueChange={(value) => {
            if (!dirty && !busy) setDetailTab(String(value));
          }}
          className="gap-5"
        >
          <TabsList variant="line" className="border-b border-border">
            <TabsTrigger value="overview">
              {t(($) => $.plaza.memory_manager.overview)}
            </TabsTrigger>
            <TabsTrigger value="memory">
              {t(($) => $.plaza.memory_manager.title)}
            </TabsTrigger>
          </TabsList>
          <TabsContent value="overview">
            <CapabilityTree
              key={selected.id}
              listing={selected}
              installations={installationsFor(selected)}
              wsId={wsId}
              userId={userId}
            />
          </TabsContent>
          <TabsContent value="memory">
            <MemoryNotebook
              onDirtyChange={handleDirty}
              onBusyChange={handleBusy}
              origin="public"
              userId={userId}
              wsId={wsId}
              scope={{ listingId: selected.id }}
            />
          </TabsContent>
        </Tabs>
        {detailTab === "overview" && roleDraft === null && (
          <div className="flex flex-wrap gap-2">
            {installationsFor(selected).map((i) => (
              <Button
                key={i.agentId}
                variant="outline"
                onClick={() => onInstall(selected, i.agentId)}
              >
                {t(($) => $.plaza.update_capability)} · {i.name}
              </Button>
            ))}
            {selected.canPublish && (
              <Button variant="ghost" onClick={() => onPublish(selected)}>
                {t(($) => $.plaza.publish_update)}
              </Button>
            )}
            {selected.canWithdraw && (
              <Button variant="ghost" onClick={() => onWithdraw(selected)}>
                {t(($) => $.plaza.withdraw)}
              </Button>
            )}
          </div>
        )}
      </section>
    );
  }
  return (
    <section className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4 rounded-2xl border border-brand/10 bg-gradient-to-br from-brand/10 via-background to-brand/5 px-6 py-8 md:px-8">
        <div className="max-w-xl">
          <h2 className="text-title-lg font-semibold tracking-tight">
            {t(($) => $.plaza.catalog.headline)}
          </h2>
        </div>
        <div className="flex size-16 items-center justify-center rounded-2xl border border-border bg-background shadow-surface">
          <Bot className="size-8" />
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <label className="relative min-w-48 flex-1">
          <Search className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            className="pl-9"
            aria-label={t(($) => $.plaza.catalog.search)}
            placeholder={t(($) => $.plaza.catalog.search)}
            value={search}
            maxLength={200}
            onChange={(e) => setSearch(e.target.value)}
          />
        </label>
        <select
          className="h-9 rounded-md border bg-background px-3 text-body"
          aria-label={t(($) => $.plaza.role_tags.label)}
          value={role}
          onChange={(e) => setRole(e.target.value)}
        >
          <option value="">{t(($) => $.plaza.catalog.all_roles)}</option>
          {[...plazaRoles, ...customRoles].map((value) => (
            <option key={value} value={value}>{roleLabel(value)}</option>
          ))}
          {role.startsWith(customPlazaRolePrefix) && !customRoles.includes(role) && (
            <option value={role}>{roleLabel(role)}</option>
          )}
        </select>
        {roleOptions.isError && (
          <Button variant="ghost" onClick={() => void roleOptions.refetch()}>
            {t(($) => $.plaza.role_tags.retry)}
          </Button>
        )}
        <div className="flex gap-1">
          <Button
            variant={view === "agents" ? "secondary" : "ghost"}
            aria-pressed={view === "agents"}
            onClick={() => setView("agents")}
          >
            <Bot className="size-4" />
            {t(($) => $.plaza.catalog.discover)}
          </Button>
          <Button
            variant={view === "people" ? "secondary" : "ghost"}
            aria-pressed={view === "people"}
            onClick={() => setView("people")}
          >
            <Users className="size-4" />
            {t(($) => $.plaza.catalog.people)}
          </Button>
        </div>
        {author && (
          <Button variant="outline" onClick={() => setAuthor("")}>
            {t(($) => $.plaza.catalog.all_authors)} ×
          </Button>
        )}
      </div>
      {listings.isPending && <p role="status">{t(($) => $.plaza.loading)}</p>}
      {listings.error && (
        <p role="alert">
          {t(($) => $.plaza.failed)}{" "}
          <Button variant="ghost" onClick={() => void listings.refetch()}>
            {t(($) => $.plaza.retry)}
          </Button>
        </p>
      )}
      {!listings.isPending && items.length === 0 && (
        <p className="py-16 text-center text-body text-muted-foreground">
          {t(($) => $.plaza.catalog.no_results)}
        </p>
      )}
      {view === "agents"
        ? cards(items)
        : [...new Set(items.map((i) => i.ownerId))].map((id) => {
            const group = items.filter((i) => i.ownerId === id);
            return (
              <section key={id} className="space-y-4">
                <div className="flex items-center gap-3">
                  <div className="flex size-9 items-center justify-center rounded-full bg-muted text-body font-medium">
                    {group[0]?.author.slice(0, 1) || "?"}
                  </div>
                  <h3 className="text-title-sm font-semibold">
                    {group[0]?.author}
                  </h3>
                </div>
                {cards(group)}
              </section>
            );
          })}
      {listings.hasNextPage && (
        <div className="text-center">
          <Button
            variant="outline"
            disabled={listings.isFetchingNextPage}
            onClick={() => void listings.fetchNextPage()}
          >
            {t(($) => $.plaza.catalog.load_more)}
          </Button>
        </div>
      )}
    </section>
  );
}
