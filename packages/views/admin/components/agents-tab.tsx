"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowRight } from "@multica/ui/icons";
import { adminAgentListOptions, type AdminAgent } from "@multica/core/admin";
import { paths } from "@multica/core/paths";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { AdminSearch } from "./admin-search";
import { FilterChips } from "./admin-filter-chips";
import { AdminError, AdminLoading } from "./admin-states";
import { AdminTable, type AdminColumn } from "./admin-table";
import { formatAdminDateTime } from "../format";

type StatusFilter = "all" | "online" | "offline";

const WINDOW_OPTIONS = ["7", "30", "90"] as const;
type WindowDays = (typeof WINDOW_OPTIONS)[number];

/**
 * Cross-workspace agent fleet. Each row is one agent with the workspace it
 * belongs to, its runtime reachability, current workload and task activity over
 * a selectable window (default 7 days); the Enter action drills through to the
 * agent's detail page in its own workspace (a super admin can open any
 * workspace).
 */
export function AgentsTab() {
  const { t } = useT("admin");
  const [query, setQuery] = useState("");
  const [status, setStatus] = useState<StatusFilter>("all");
  const [days, setDays] = useState<WindowDays>("7");
  const { data, isLoading, isError } = useQuery(adminAgentListOptions(Number(days)));

  const filtered = useMemo<AdminAgent[]>(() => {
    const q = query.trim().toLowerCase();
    return (data ?? []).filter((agent) => {
      if (status === "online" && agent.runtime_status !== "online") return false;
      if (status === "offline" && agent.runtime_status === "online") return false;
      if (!q) return true;
      return (
        agent.name.toLowerCase().includes(q) ||
        agent.workspace_name.toLowerCase().includes(q) ||
        agent.workspace_slug.toLowerCase().includes(q) ||
        (agent.provider ?? "").toLowerCase().includes(q) ||
        (agent.owner_name ?? "").toLowerCase().includes(q) ||
        (agent.owner_email ?? "").toLowerCase().includes(q)
      );
    });
  }, [data, query, status]);

  const columns = useMemo<Array<AdminColumn<AdminAgent>>>(
    () => [
      {
        id: "name",
        header: t(($) => $.agents.name),
        sortValue: (agent) => agent.name,
        cell: (agent) => (
          <div className="flex items-center gap-2">
            <span className="truncate font-medium">
              {agent.name || t(($) => $.agents.unnamed)}
            </span>
            {agent.archived_at ? (
              <Badge variant="outline">{t(($) => $.agents.archived)}</Badge>
            ) : null}
          </div>
        ),
      },
      {
        id: "workspace",
        header: t(($) => $.agents.workspace),
        sortValue: (agent) => agent.workspace_name,
        cell: (agent) => (
          <div className="min-w-0">
            <div className="truncate">{agent.workspace_name}</div>
            <div className="truncate text-caption text-muted-foreground">
              {agent.workspace_slug}
            </div>
          </div>
        ),
      },
      {
        id: "owner",
        header: t(($) => $.agents.owner),
        sortValue: (agent) => agent.owner_name ?? "",
        cell: (agent) =>
          agent.owner_name || agent.owner_email ? (
            <div className="min-w-0">
              {agent.owner_name ? (
                <div className="truncate">{agent.owner_name}</div>
              ) : null}
              {agent.owner_email ? (
                <div className="truncate text-caption text-muted-foreground">
                  {agent.owner_email}
                </div>
              ) : null}
            </div>
          ) : (
            <span className="text-muted-foreground">—</span>
          ),
      },
      {
        id: "provider",
        header: t(($) => $.agents.provider),
        sortValue: (agent) => agent.provider ?? "",
        cellClassName: "text-muted-foreground",
        cell: (agent) => agent.provider || "—",
      },
      {
        id: "status",
        header: t(($) => $.agents.status),
        sortValue: (agent) => (agent.runtime_status === "online" ? 0 : 1),
        cell: (agent) => {
          const online = agent.runtime_status === "online";
          const label = agent.runtime_status
            ? online
              ? t(($) => $.agents.status_online)
              : t(($) => $.agents.status_offline)
            : t(($) => $.agents.unknown_status);
          return (
            <Badge variant={online ? "secondary" : "outline"}>
              <span
                className={cn(
                  "size-1.5 rounded-full",
                  online ? "bg-success" : "bg-muted-foreground",
                )}
              />
              {label}
            </Badge>
          );
        },
      },
      {
        id: "workload",
        header: t(($) => $.agents.workload),
        align: "right",
        sortValue: (agent) => agent.running_count,
        cell: (agent) => (
          <span className="tabular-nums">
            {agent.running_count}
            <span className="text-muted-foreground"> / {agent.queued_count}</span>
          </span>
        ),
      },
      {
        id: "tasks",
        header: t(($) => $.agents.tasks_window, { n: days }),
        align: "right",
        sortValue: (agent) => agent.tasks,
        cell: (agent) => <span className="tabular-nums">{agent.tasks}</span>,
      },
      {
        id: "last_active",
        header: t(($) => $.agents.last_active),
        sortValue: (agent) => agent.last_active_at ?? "",
        cellClassName: "text-muted-foreground",
        cell: (agent) =>
          agent.last_active_at
            ? formatAdminDateTime(agent.last_active_at)
            : t(($) => $.agents.never),
      },
      {
        id: "created",
        header: t(($) => $.agents.created),
        sortValue: (agent) => agent.created_at,
        cellClassName: "text-muted-foreground",
        cell: (agent) => formatAdminDateTime(agent.created_at),
      },
    ],
    [t, days],
  );

  if (isLoading) return <AdminLoading />;
  if (isError) return <AdminError message={t(($) => $.error)} />;

  return (
    <AdminTable
      rows={filtered}
      columns={columns}
      getRowId={(agent) => agent.id}
      emptyMessage={t(($) => $.empty)}
      toolbar={
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          <AdminSearch
            value={query}
            onChange={setQuery}
            placeholder={t(($) => $.agents.search_placeholder)}
          />
          <FilterChips
            label={t(($) => $.agents.filter_status)}
            value={status}
            onChange={setStatus}
            options={[
              { value: "all", label: t(($) => $.filters.all) },
              { value: "online", label: t(($) => $.agents.status_online) },
              { value: "offline", label: t(($) => $.agents.status_offline) },
            ]}
          />
          <FilterChips
            label={t(($) => $.tasks_range)}
            value={days}
            onChange={setDays}
            options={WINDOW_OPTIONS.map((value) => ({
              value,
              label: t(($) => $.usage.range_days, { n: value }),
            }))}
          />
        </div>
      }
      renderRowAction={(agent) => (
        <Button
          size="sm"
          variant="outline"
          nativeButton={false}
          render={
            <AppLink
              href={paths.workspace(agent.workspace_slug).agentDetail(agent.id)}
              newTabTitle={agent.name}
            />
          }
        >
          {t(($) => $.agents.enter)}
          <ArrowRight />
        </Button>
      )}
    />
  );
}
