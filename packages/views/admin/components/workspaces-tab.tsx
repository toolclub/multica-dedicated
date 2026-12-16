"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowRight } from "@multica/ui/icons";
import {
  adminWorkspaceListOptions,
  type AdminWorkspace,
} from "@multica/core/admin";
import { paths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { AppLink } from "../../navigation";
import { WorkspaceAvatar } from "../../workspace/workspace-avatar";
import { useT } from "../../i18n";
import { AdminSearch } from "./admin-search";
import { FilterChips } from "./admin-filter-chips";
import { AdminError, AdminLoading } from "./admin-states";
import { AdminTable, type AdminColumn } from "./admin-table";
import { formatAdminDateTime } from "../format";

const WINDOW_OPTIONS = ["7", "30", "90"] as const;
type WindowDays = (typeof WINDOW_OPTIONS)[number];

/** Name-over-email cell for the owner column; em dash when both are absent. */
function PersonCell({ name, email }: { name: string | null; email: string | null }) {
  if (!name && !email) return <span className="text-muted-foreground">—</span>;
  return (
    <div className="min-w-0">
      {name ? <div className="truncate">{name}</div> : null}
      {email ? (
        <div className="truncate text-caption text-muted-foreground">{email}</div>
      ) : null}
    </div>
  );
}

/**
 * Every workspace on the instance with the rollup counts that make the console
 * worth opening. Sortable by any numeric/timestamp column; the Enter action
 * opens the workspace (a super admin already has access to every slug listed).
 * The task-activity window is selectable (7/30/90 days).
 */
export function WorkspacesTab() {
  const { t } = useT("admin");
  const [query, setQuery] = useState("");
  const [days, setDays] = useState<WindowDays>("7");
  const { data, isLoading, isError } = useQuery(
    adminWorkspaceListOptions(Number(days)),
  );

  const filtered = useMemo<AdminWorkspace[]>(() => {
    const list = data ?? [];
    const q = query.trim().toLowerCase();
    if (!q) return list;
    return list.filter(
      (ws) =>
        ws.name.toLowerCase().includes(q) ||
        ws.slug.toLowerCase().includes(q) ||
        ws.issue_prefix.toLowerCase().includes(q) ||
        (ws.description ?? "").toLowerCase().includes(q) ||
        (ws.owner_name ?? "").toLowerCase().includes(q) ||
        (ws.owner_email ?? "").toLowerCase().includes(q),
    );
  }, [data, query]);

  const columns = useMemo<Array<AdminColumn<AdminWorkspace>>>(
    () => [
      {
        id: "name",
        header: t(($) => $.workspaces.name),
        sortValue: (ws) => ws.name,
        cell: (ws) => (
          <div className="flex items-center gap-2.5">
            <WorkspaceAvatar name={ws.name} avatarUrl={ws.avatar_url} size="sm" />
            <div className="min-w-0">
              <div className="truncate font-medium">{ws.name}</div>
              <div className="truncate text-caption text-muted-foreground">
                {ws.slug}
              </div>
            </div>
          </div>
        ),
      },
      {
        id: "cli_version",
        header: t(($) => $.workspaces.cli_version),
        sortValue: (ws) => ws.cli_version ?? "",
        cellClassName: "text-muted-foreground",
        cell: (ws) => ws.cli_version || "—",
      },
      {
        id: "owner",
        header: t(($) => $.workspaces.owner),
        sortValue: (ws) => ws.owner_name ?? "",
        cell: (ws) => (
          <PersonCell name={ws.owner_name} email={ws.owner_email} />
        ),
      },
      {
        id: "members",
        header: t(($) => $.workspaces.members),
        align: "right",
        sortValue: (ws) => ws.member_count,
        cell: (ws) => <span className="tabular-nums">{ws.member_count}</span>,
      },
      {
        id: "agents",
        header: t(($) => $.workspaces.agents),
        align: "right",
        sortValue: (ws) => ws.agent_count,
        cell: (ws) => <span className="tabular-nums">{ws.agent_count}</span>,
      },
      {
        id: "issues",
        header: t(($) => $.workspaces.issues),
        align: "right",
        sortValue: (ws) => ws.issue_count,
        cell: (ws) => <span className="tabular-nums">{ws.issue_count}</span>,
      },
      {
        id: "runtimes_online",
        header: t(($) => $.workspaces.runtimes_online),
        align: "right",
        sortValue: (ws) => ws.runtime_online_count,
        cell: (ws) => (
          <span className="tabular-nums">{ws.runtime_online_count}</span>
        ),
      },
      {
        id: "tasks",
        header: t(($) => $.workspaces.tasks_window, { n: days }),
        align: "right",
        sortValue: (ws) => ws.tasks,
        cell: (ws) => <span className="tabular-nums">{ws.tasks}</span>,
      },
      {
        id: "last_active",
        header: t(($) => $.workspaces.last_active),
        sortValue: (ws) => ws.last_active_at ?? "",
        cellClassName: "text-muted-foreground",
        cell: (ws) =>
          ws.last_active_at ? formatAdminDateTime(ws.last_active_at) : "—",
      },
      {
        id: "created",
        header: t(($) => $.workspaces.created),
        sortValue: (ws) => ws.created_at,
        cellClassName: "text-muted-foreground",
        cell: (ws) => formatAdminDateTime(ws.created_at),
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
      getRowId={(ws) => ws.id}
      emptyMessage={t(($) => $.empty)}
      toolbar={
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          <AdminSearch
            value={query}
            onChange={setQuery}
            placeholder={t(($) => $.workspaces.search_placeholder)}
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
      renderRowAction={(ws) => (
        <Button
          size="sm"
          variant="outline"
          nativeButton={false}
          render={
            <AppLink
              href={paths.workspace(ws.slug).issues()}
              newTabTitle={ws.name}
            />
          }
        >
          {t(($) => $.workspaces.enter)}
          <ArrowRight />
        </Button>
      )}
    />
  );
}
