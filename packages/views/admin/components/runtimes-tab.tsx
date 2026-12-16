"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { adminRuntimeListOptions, type AdminRuntime } from "@multica/core/admin";
import { Badge } from "@multica/ui/components/ui/badge";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { AdminSearch } from "./admin-search";
import { FilterChips } from "./admin-filter-chips";
import { AdminError, AdminLoading } from "./admin-states";
import { AdminTable, type AdminColumn } from "./admin-table";
import { formatAdminDateTime } from "../format";

type StatusFilter = "all" | "online" | "offline";

const displayName = (runtime: AdminRuntime) =>
  runtime.custom_name || runtime.name;

/**
 * Cross-workspace runtime fleet. Filters by online state and provider so an
 * operator can isolate one provider's machines (or everything currently down)
 * without opening each workspace's Runtimes page.
 */
export function RuntimesTab() {
  const { t } = useT("admin");
  const [query, setQuery] = useState("");
  const [status, setStatus] = useState<StatusFilter>("all");
  const [provider, setProvider] = useState<string>("all");
  const { data, isLoading, isError } = useQuery(adminRuntimeListOptions());

  const providers = useMemo(() => {
    const seen = new Set<string>();
    for (const runtime of data ?? []) {
      if (runtime.provider) seen.add(runtime.provider);
    }
    return Array.from(seen).sort();
  }, [data]);

  const filtered = useMemo<AdminRuntime[]>(() => {
    const q = query.trim().toLowerCase();
    return (data ?? []).filter((runtime) => {
      if (status === "online" && runtime.status !== "online") return false;
      if (status === "offline" && runtime.status === "online") return false;
      if (provider !== "all" && runtime.provider !== provider) return false;
      if (!q) return true;
      return (
        displayName(runtime).toLowerCase().includes(q) ||
        runtime.workspace_name.toLowerCase().includes(q) ||
        runtime.workspace_slug.toLowerCase().includes(q) ||
        runtime.provider.toLowerCase().includes(q) ||
        (runtime.daemon_id ?? "").toLowerCase().includes(q)
      );
    });
  }, [data, query, status, provider]);

  const columns = useMemo<Array<AdminColumn<AdminRuntime>>>(
    () => [
      {
        id: "name",
        header: t(($) => $.runtimes.name),
        sortValue: (runtime) => displayName(runtime),
        cell: (runtime) => (
          <div className="truncate font-medium">
            {displayName(runtime) || t(($) => $.runtimes.unnamed)}
          </div>
        ),
      },
      {
        id: "workspace",
        header: t(($) => $.runtimes.workspace),
        sortValue: (runtime) => runtime.workspace_name,
        cell: (runtime) => (
          <div className="min-w-0">
            <div className="truncate">{runtime.workspace_name}</div>
            <div className="truncate text-caption text-muted-foreground">
              {runtime.workspace_slug}
            </div>
          </div>
        ),
      },
      {
        id: "provider",
        header: t(($) => $.runtimes.provider),
        sortValue: (runtime) => runtime.provider,
        cellClassName: "text-muted-foreground",
        cell: (runtime) => runtime.provider || "—",
      },
      {
        id: "status",
        header: t(($) => $.runtimes.status),
        // Online first regardless of direction is what an operator wants, so
        // sort by a rank rather than the raw label.
        sortValue: (runtime) => (runtime.status === "online" ? 0 : 1),
        cell: (runtime) => {
          const online = runtime.status === "online";
          return (
            <Badge variant={online ? "secondary" : "outline"}>
              <span
                className={cn(
                  "size-1.5 rounded-full",
                  online ? "bg-success" : "bg-muted-foreground",
                )}
              />
              {runtime.status || t(($) => $.runtimes.unknown_status)}
            </Badge>
          );
        },
      },
      {
        id: "last_seen",
        header: t(($) => $.runtimes.last_seen),
        sortValue: (runtime) => runtime.last_seen_at ?? "",
        cellClassName: "text-muted-foreground",
        cell: (runtime) =>
          runtime.last_seen_at
            ? formatAdminDateTime(runtime.last_seen_at)
            : t(($) => $.runtimes.never),
      },
      {
        id: "created",
        header: t(($) => $.runtimes.created),
        sortValue: (runtime) => runtime.created_at,
        cellClassName: "text-muted-foreground",
        cell: (runtime) => formatAdminDateTime(runtime.created_at),
      },
    ],
    [t],
  );

  if (isLoading) return <AdminLoading />;
  if (isError) return <AdminError message={t(($) => $.error)} />;

  return (
    <AdminTable
      rows={filtered}
      columns={columns}
      getRowId={(runtime) => runtime.id}
      emptyMessage={t(($) => $.empty)}
      toolbar={
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          <AdminSearch
            value={query}
            onChange={setQuery}
            placeholder={t(($) => $.runtimes.search_placeholder)}
          />
          <FilterChips
            label={t(($) => $.runtimes.filter_status)}
            value={status}
            onChange={setStatus}
            options={[
              { value: "all", label: t(($) => $.filters.all) },
              { value: "online", label: t(($) => $.runtimes.status_online) },
              { value: "offline", label: t(($) => $.runtimes.status_offline) },
            ]}
          />
          {providers.length > 1 ? (
            <FilterChips
              label={t(($) => $.runtimes.filter_provider)}
              value={provider}
              onChange={setProvider}
              options={[
                { value: "all", label: t(($) => $.filters.all) },
                ...providers.map((name) => ({ value: name, label: name })),
              ]}
            />
          ) : null}
        </div>
      }
    />
  );
}
