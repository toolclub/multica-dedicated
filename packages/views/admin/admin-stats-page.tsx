"use client";

import { useEffect, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Activity,
  ArrowLeft,
  Building2,
  ChevronLeft,
  ChevronRight,
  Coins,
  Download,
  Hash,
  Layers,
  ListChecks,
  Maximize2,
  Server,
  Clock as Timer,
  Crown as Trophy,
  ShieldCheck as UserCheck,
  Users,
} from "@multica/ui/icons";
import {
  adminAgentListOptions,
  adminRuntimeListOptions,
  adminStatsOptions,
  adminUsageOptions,
  adminUserListOptions,
  adminWorkspaceListOptions,
  type AdminAgent,
  type AdminRuntime,
  type AdminStats,
  type AdminUsage,
  type AdminUser,
  type AdminWorkspace,
} from "@multica/core/admin";
import { paths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { downloadCsv } from "./csv";
import { AdminError, AdminLoading } from "./components/admin-states";
import {
  UsageGrowthChart,
  UsageRuntimeChart,
  UsageTasksChart,
  UsageThroughputChart,
  UsageTokensChart,
} from "./components/usage-charts";
import {
  activityFraction,
  agentActivityScore,
  distribution,
  rankAgents,
  rankWorkspaces,
  workspaceActivityScore,
} from "./activity";
import {
  formatAdminCompact,
  formatAdminDateTime,
  formatAdminDayLabel,
  formatAdminDuration,
  formatAdminPercent,
} from "./format";

const RANGE_OPTIONS = [7, 30, 90] as const;

// One template per ranking so the header and body rows line up exactly.
const WORKSPACE_GRID =
  "2rem minmax(0,1.6fr) minmax(0,1fr) 4rem 4rem 4rem 4.5rem 4.5rem minmax(6rem,1.1fr) minmax(0,1fr)";
const AGENT_GRID =
  "2rem minmax(0,1.4fr) minmax(0,1.2fr) minmax(0,1fr) 4rem 5rem minmax(6rem,1.1fr) minmax(0,1fr)";
const PROJECT_GRID = "2rem minmax(0,1.4fr) minmax(0,1fr) 4.5rem 4.5rem 4.5rem minmax(6rem,1.1fr)";
const CONTRIBUTOR_GRID = "2rem minmax(0,1.4fr) 5rem 5rem 5rem";

/** A ranking column carries its own alignment so header and body agree. */
type RankColumn = { label: string; align?: "right" };

const PAGE_SIZES = [10, 25, 50, 100] as const;

// Pair chart tones with semantic colors so reports follow the active theme.
type Accent = { bar: string; chip: string; text: string };
const ACCENTS: Accent[] = [
  { bar: "bg-info", chip: "bg-info/12 text-info", text: "text-info" },
  { bar: "bg-brand", chip: "bg-brand/12 text-brand", text: "text-brand" },
  { bar: "bg-success", chip: "bg-success/12 text-success", text: "text-success" },
  { bar: "bg-warning", chip: "bg-warning/12 text-warning", text: "text-warning" },
  { bar: "bg-destructive", chip: "bg-destructive/12 text-destructive", text: "text-destructive" },
  { bar: "bg-chart-2", chip: "bg-chart-2/12 text-chart-2", text: "text-chart-2" },
  { bar: "bg-chart-4", chip: "bg-chart-4/12 text-chart-4", text: "text-chart-4" },
  { bar: "bg-chart-5", chip: "bg-chart-5/12 text-chart-5", text: "text-chart-5" },
];
function accent(index: number): Accent {
  return ACCENTS[index % ACCENTS.length]!;
}

/** Gold / silver / bronze for the top three ranks. */
const MEDALS = [
  "bg-warning/20 text-warning ring-1 ring-warning/50",
  "bg-muted-foreground/20 text-muted-foreground ring-1 ring-muted-foreground/50",
  "bg-chart-3/20 text-chart-3 ring-1 ring-chart-3/50",
];

/**
 * Client-side pagination for the report lists. The payloads are already in
 * memory, so paging is a view concern; default page size is 10 and the page
 * resets whenever the underlying list or page size changes.
 */
function usePager(total: number, initialPageSize = 10) {
  const [pageSize, setPageSize] = useState<number>(initialPageSize);
  const [page, setPage] = useState(0);
  const pageCount = Math.max(1, Math.ceil(total / pageSize));
  const currentPage = Math.min(page, pageCount - 1);
  const start = currentPage * pageSize;

  useEffect(() => {
    setPage(0);
  }, [total, pageSize]);

  return {
    page: currentPage,
    setPage,
    pageSize,
    setPageSize,
    pageCount,
    start,
    from: total === 0 ? 0 : start + 1,
    to: Math.min(start + pageSize, total),
  };
}

function Pager({
  total,
  page,
  pageCount,
  from,
  to,
  pageSize,
  onPage,
  onPageSize,
  always,
}: {
  total: number;
  page: number;
  pageCount: number;
  from: number;
  to: number;
  pageSize: number;
  onPage: (page: number) => void;
  onPageSize: (size: number) => void;
  always: boolean;
}) {
  const { t } = useT("admin");
  if (!always && total <= pageSize) return null;
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border px-3 py-2">
      <span className="text-caption text-muted-foreground tabular-nums">
        {t(($) => $.table.range, { from, to, total })}
      </span>
      <div className="flex flex-wrap items-center gap-3">
        <div className="flex items-center gap-1">
          <span className="text-caption text-muted-foreground">
            {t(($) => $.table.page_size)}
          </span>
          {PAGE_SIZES.map((size) => (
            <Button
              key={size}
              size="sm"
              variant={size === pageSize ? "secondary" : "ghost"}
              className="h-7 px-2 text-caption tabular-nums"
              onClick={() => onPageSize(size)}
            >
              {size}
            </Button>
          ))}
        </div>
        <div className="flex items-center gap-1">
          <Button
            size="icon-sm"
            variant="outline"
            aria-label={t(($) => $.table.previous)}
            disabled={page === 0}
            onClick={() => onPage(page - 1)}
          >
            <ChevronLeft />
          </Button>
          <span className="min-w-14 text-center text-caption tabular-nums">
            {page + 1} / {pageCount}
          </span>
          <Button
            size="icon-sm"
            variant="outline"
            aria-label={t(($) => $.table.next)}
            disabled={page >= pageCount - 1}
            onClick={() => onPage(page + 1)}
          >
            <ChevronRight />
          </Button>
        </div>
      </div>
    </div>
  );
}

/**
 * `/admin/stats` — the super-admin statistics report.
 *
 * Where the console tabs are entity browsers (one list per table), this page is
 * the cross-cutting read: activity rankings, the issue backlog shape, daily
 * throughput, contributors, project activity, fleet/version adoption and the
 * token/usage rollups in one report. Everything is assembled read-only from the
 * endpoints the console already calls — `/api/admin/stats` adds the aggregates
 * the base tables can answer without any new schema.
 *
 * Workspace and agent "activity" is a documented weighted score (see
 * ../activity) rather than a raw count, so the ranking reflects work produced
 * in the trailing 7 days. The issue/usage sections honour the day-range picker.
 */
export function AdminStatsPage() {
  const { t } = useT("admin");
  const [days, setDays] = useState<number>(30);
  const usage = useQuery(adminUsageOptions(days));
  const stats = useQuery(adminStatsOptions(days));
  const workspaces = useQuery(adminWorkspaceListOptions(days));
  const agents = useQuery(adminAgentListOptions(days));
  const runtimes = useQuery(adminRuntimeListOptions());
  const users = useQuery(adminUserListOptions());

  const isLoading =
    usage.isLoading ||
    stats.isLoading ||
    workspaces.isLoading ||
    agents.isLoading ||
    runtimes.isLoading ||
    users.isLoading;
  const isError =
    usage.isError ||
    stats.isError ||
    workspaces.isError ||
    agents.isError ||
    runtimes.isError ||
    users.isError;

  if (isLoading) {
    return (
      <div className="flex min-h-svh items-center justify-center bg-background">
        <AdminLoading />
      </div>
    );
  }
  if (isError) {
    return (
      <div className="flex min-h-svh items-center justify-center bg-background">
        <AdminError message={t(($) => $.error)} />
      </div>
    );
  }

  return (
    <StatsContent
      usage={usage.data!}
      stats={stats.data!}
      workspaces={workspaces.data ?? []}
      agents={agents.data ?? []}
      runtimes={runtimes.data ?? []}
      users={users.data ?? []}
      days={days}
      onDaysChange={setDays}
    />
  );
}

function StatsContent({
  usage,
  stats,
  workspaces,
  agents,
  runtimes,
  users,
  days,
  onDaysChange,
}: {
  usage: AdminUsage;
  stats: AdminStats;
  workspaces: AdminWorkspace[];
  agents: AdminAgent[];
  runtimes: AdminRuntime[];
  users: AdminUser[];
  days: number;
  onDaysChange: (days: number) => void;
}) {
  const { t } = useT("admin");
  const kpis = usage.kpis;

  const rankedWorkspaces = rankWorkspaces(workspaces);
  const rankedAgents = rankAgents(agents);
  const maxWorkspaceScore = rankedWorkspaces.length
    ? workspaceActivityScore(rankedWorkspaces[0]!)
    : 0;
  const maxAgentScore = rankedAgents.length
    ? agentActivityScore(rankedAgents[0]!)
    : 0;

  const trend = usage.trend.map((point) => ({
    ...point,
    label: formatAdminDayLabel(point.date),
  }));
  const tasks = usage.trend.map((point) => ({
    label: formatAdminDayLabel(point.date),
    ok: Math.max(point.tasks - point.failures, 0),
    failures: point.failures,
  }));
  const growth = usage.growth.map((point) => ({
    ...point,
    label: formatAdminDayLabel(point.date),
  }));
  const throughput = stats.throughput.map((point) => ({
    ...point,
    label: formatAdminDayLabel(point.date),
  }));

  // Fleet / client distributions derived from the console lists.
  const runtimeProviders = Array.from(
    runtimes.reduce((acc, runtime) => {
      const key = runtime.provider || t(($) => $.stats.unknown_version);
      const entry = acc.get(key) ?? { key, count: 0, online: 0 };
      entry.count += 1;
      if (runtime.status === "online") entry.online += 1;
      acc.set(key, entry);
      return acc;
    }, new Map<string, { key: string; count: number; online: number }>()),
  )
    .map(([, entry]) => entry)
    .sort((a, b) => b.count - a.count || a.key.localeCompare(b.key));
  const runtimeModes = distribution(runtimes, (row) => row.runtime_mode);
  const agentStatuses = distribution(agents, (row) => row.status);
  const cliVersions = stats.cli_versions.map((row) => ({
    key: row.version || t(($) => $.stats.unknown_version),
    count: row.count,
  }));

  const superAdmins = users.filter((user) => user.is_super_admin).length;
  const onboarded = users.filter((user) => user.onboarded_at).length;

  const lastActive = (iso: string | null) =>
    iso ? formatAdminDateTime(iso) : t(($) => $.stats.never);
  const owner = (name: string | null, email: string | null) =>
    name || email || "—";

  const workspaceRows = rankedWorkspaces.map((ws, index) => ({
    key: ws.id,
    cells: [
      <Rank key="rank" index={index} />,
      <div key="name" className="min-w-0">
        <div className="truncate font-medium">{ws.name || ws.slug}</div>
        <div className="truncate text-caption text-muted-foreground">{ws.slug}</div>
      </div>,
      <span key="owner" className="truncate text-muted-foreground">
        {owner(ws.owner_name, ws.owner_email)}
      </span>,
      <Num key="members" v={ws.member_count} />,
      <Num key="agents" v={ws.agent_count} />,
      <Num key="issues" v={ws.issue_count} />,
      <Num key="tasks" v={ws.tasks} />,
      <Num key="runtimes" v={ws.runtime_online_count} />,
      <ActivityBar
        key="activity"
        fraction={activityFraction(workspaceActivityScore(ws), maxWorkspaceScore)}
        label={String(workspaceActivityScore(ws))}
        color={accent(index).bar}
      />,
      <span key="last" className="truncate text-muted-foreground">
        {lastActive(ws.last_active_at)}
      </span>,
    ],
  }));

  const agentRows = rankedAgents.map((agent, index) => ({
    key: agent.id,
    cells: [
      <Rank key="rank" index={index} />,
      <span key="name" className="truncate font-medium">
        {agent.name}
      </span>,
      <span key="ws" className="truncate text-muted-foreground">
        {agent.workspace_name}
      </span>,
      <span key="owner" className="truncate text-muted-foreground">
        {owner(agent.owner_name, agent.owner_email)}
      </span>,
      <Num key="tasks" v={agent.tasks} />,
      <span key="load" className="text-right tabular-nums text-muted-foreground">
        {agent.running_count} / {agent.queued_count}
      </span>,
      <ActivityBar
        key="activity"
        fraction={activityFraction(agentActivityScore(agent), maxAgentScore)}
        label={String(agentActivityScore(agent))}
        color={accent(index).bar}
      />,
      <span key="last" className="truncate text-muted-foreground">
        {lastActive(agent.last_active_at)}
      </span>,
    ],
  }));

  const projectRows = stats.projects.map((project, index) => {
    const done = project.done;
    const total = project.issues;
    return {
      key: project.project_id,
      cells: [
        <Rank key="rank" index={index} />,
        <span key="title" className="truncate font-medium">
          {project.title || project.project_id}
        </span>,
        <span key="ws" className="truncate text-muted-foreground">
          {project.workspace_name}
        </span>,
        <Num key="issues" v={total} />,
        <Num key="done" v={done} />,
        <Num key="open" v={project.open} />,
        <ActivityBar
          key="progress"
          fraction={total > 0 ? done / total : 0}
          label={formatAdminPercent(total > 0 ? done / total : 0)}
          color={accent(index).bar}
        />,
      ],
    };
  });

  const contributorRows = stats.top_creators.map((creator, index) => ({
    key: creator.user_id,
    cells: [
      <Rank key="rank" index={index} />,
      <div key="name" className="min-w-0">
        <div className="truncate font-medium">{creator.name || creator.email}</div>
        {creator.name && creator.email ? (
          <div className="truncate text-caption text-muted-foreground">
            {creator.email}
          </div>
        ) : null}
      </div>,
      <Num key="issues" v={creator.issues} />,
      <Num key="comments" v={creator.comments} />,
      <Num key="total" v={creator.issues + creator.comments} />,
    ],
  }));

  return (
    // Bounded height + internal scroll. `[&>*]:shrink-0` matters: <Card> sets
    // `overflow-hidden`, which zeroes a flex item's automatic minimum size, so
    // without it the tallest cards (the ranking tables) shrink to their padding
    // and clip their content inside this `flex h-svh flex-col` root.
    <div className="relative flex h-svh flex-col gap-6 overflow-y-auto bg-background px-8 pt-6 pb-10 [&>*]:shrink-0">
      <header className="flex flex-wrap items-center justify-between gap-4">
        <div className="flex items-center gap-3">
          <span className="flex size-11 items-center justify-center rounded-xl bg-primary/10 text-primary">
            <Trophy className="size-6" />
          </span>
          <div>
            <h1 className="text-display-sm font-semibold">
              {t(($) => $.stats.title)}
            </h1>
            <p className="text-body text-muted-foreground">
              {t(($) => $.stats.subtitle, { n: days })}
            </p>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex items-center gap-1">
            {RANGE_OPTIONS.map((option) => (
              <Button
                key={option}
                size="sm"
                variant={option === days ? "secondary" : "outline"}
                onClick={() => onDaysChange(option)}
              >
                {t(($) => $.usage.range_days, { n: option })}
              </Button>
            ))}
          </div>
          <Button
            size="sm"
            variant="outline"
            nativeButton={false}
            render={<AppLink href={paths.adminOverview()} />}
          >
            <Maximize2 />
            {t(($) => $.usage.fullscreen)}
          </Button>
          <Button
            size="sm"
            variant="outline"
            nativeButton={false}
            render={<AppLink href={paths.admin()} />}
          >
            <ArrowLeft />
            {t(($) => $.overview.exit)}
          </Button>
        </div>
      </header>

      {/* 1. Headline KPIs */}
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <BigKpi index={0} icon={<Building2 />} label={t(($) => $.usage.kpi.active_workspaces)} value={formatAdminCompact(kpis.active_workspaces)} />
        <BigKpi index={1} icon={<Users />} label={t(($) => $.usage.kpi.active_users)} value={formatAdminCompact(kpis.active_users)} />
        <BigKpi index={2} icon={<ListChecks />} label={t(($) => $.usage.kpi.tasks)} value={formatAdminCompact(kpis.tasks)} />
        <BigKpi index={3} icon={<Timer />} label={t(($) => $.usage.kpi.runtime)} value={formatAdminDuration(kpis.runtime_seconds)} />
        <BigKpi index={4} icon={<Hash />} label={t(($) => $.usage.kpi.tokens_io)} value={`${formatAdminCompact(kpis.input_tokens)} / ${formatAdminCompact(kpis.output_tokens)}`} />
        <BigKpi index={5} icon={<Coins />} label={t(($) => $.usage.kpi.tokens)} value={formatAdminCompact(kpis.total_tokens)} />
        <BigKpi
          index={6}
          icon={<Server />}
          label={t(($) => $.usage.kpi.runtimes)}
          value={`${kpis.online_runtimes} / ${kpis.total_runtimes}`}
        />
        <BigKpi
          index={7}
          icon={<UserCheck />}
          label={t(($) => $.usage.active.retention)}
          value={formatAdminPercent(usage.active.retention_7d)}
        />
      </div>

      {/* 2. Instance inventory + active users */}
      <div className="grid gap-4 lg:grid-cols-3">
        <StatCard index={0} icon={<Layers />} title={t(($) => $.usage.instance_totals)}>
          <StatRow label={t(($) => $.usage.kpi.total_workspaces)} value={formatAdminCompact(kpis.total_workspaces)} />
          <StatRow label={t(($) => $.usage.kpi.total_users)} value={formatAdminCompact(kpis.total_users)} />
          <StatRow label={t(($) => $.usage.kpi.total_issues)} value={formatAdminCompact(kpis.total_issues)} />
          <StatRow label={t(($) => $.usage.kpi.total_agents)} value={formatAdminCompact(kpis.total_agents)} />
          <StatRow label={t(($) => $.stats.total_runtimes)} value={formatAdminCompact(kpis.total_runtimes)} />
        </StatCard>
        <StatCard index={1} icon={<Activity />} title={t(($) => $.usage.active_title)}>
          <StatRow label={t(($) => $.usage.active.dau)} value={formatAdminCompact(usage.active.dau)} />
          <StatRow label={t(($) => $.usage.active.wau)} value={formatAdminCompact(usage.active.wau)} />
          <StatRow label={t(($) => $.usage.active.mau)} value={formatAdminCompact(usage.active.mau)} />
          <StatRow
            label={t(($) => $.usage.active.retention)}
            value={formatAdminPercent(usage.active.retention_7d)}
          />
          <p className="pt-1 text-caption text-muted-foreground">
            {t(($) => $.usage.active.retention_hint, {
              returning: formatAdminCompact(usage.active.returning_users),
              prev: formatAdminCompact(usage.active.prev_week_users),
            })}
          </p>
        </StatCard>
        <StatCard index={2} icon={<Users />} title={t(($) => $.stats.users)}>
          <StatRow label={t(($) => $.usage.kpi.total_users)} value={formatAdminCompact(users.length || kpis.total_users)} />
          <StatRow label={t(($) => $.stats.super_admins)} value={formatAdminCompact(superAdmins)} />
          <StatRow label={t(($) => $.stats.onboarded)} value={formatAdminCompact(onboarded)} />
          <StatRow
            label={t(($) => $.usage.chart.growth)}
            value={`+${formatAdminCompact(usage.growth.reduce((sum, point) => sum + point.signups, 0))}`}
          />
        </StatCard>
      </div>

      {/* 3. Workspace + agent activity rankings */}
      <RankingCard
        index={0}
        title={t(($) => $.stats.workspaces_title)}
        hint={t(($) => $.stats.workspaces_hint)}
        columns={[
          { label: t(($) => $.stats.rank) },
          { label: t(($) => $.usage.table.name) },
          { label: t(($) => $.agents.owner) },
          { label: t(($) => $.stats.members), align: "right" },
          { label: t(($) => $.stats.agents), align: "right" },
          { label: t(($) => $.stats.issues), align: "right" },
          { label: t(($) => $.stats.tasks_window, { n: days }), align: "right" },
          { label: t(($) => $.stats.runtimes_online), align: "right" },
          { label: t(($) => $.stats.activity) },
          { label: t(($) => $.stats.last_active) },
        ]}
        gridTemplate={WORKSPACE_GRID}
        rows={workspaceRows}
        empty={t(($) => $.empty)}
        onExport={() =>
          downloadCsv(t(($) => $.stats.workspaces_title), [
            [
              t(($) => $.stats.rank),
              t(($) => $.usage.table.name),
              t(($) => $.agents.owner),
              t(($) => $.stats.members),
              t(($) => $.stats.agents),
              t(($) => $.stats.issues),
              t(($) => $.stats.tasks_window, { n: days }),
              t(($) => $.stats.runtimes_online),
              t(($) => $.stats.score),
              t(($) => $.stats.last_active),
            ],
            ...rankedWorkspaces.map((ws, index) => [
              String(index + 1),
              ws.name || ws.slug,
              ws.owner_name ?? "",
              String(ws.member_count),
              String(ws.agent_count),
              String(ws.issue_count),
              String(ws.tasks),
              String(ws.runtime_online_count),
              String(workspaceActivityScore(ws)),
              ws.last_active_at ?? "",
            ]),
          ])
        }
      />

      <RankingCard
        index={1}
        title={t(($) => $.stats.agents_title)}
        hint={t(($) => $.stats.agents_hint)}
        columns={[
          { label: t(($) => $.stats.rank) },
          { label: t(($) => $.usage.table.name) },
          { label: t(($) => $.agents.workspace) },
          { label: t(($) => $.agents.owner) },
          { label: t(($) => $.stats.tasks_window, { n: days }), align: "right" },
          { label: t(($) => $.stats.workload), align: "right" },
          { label: t(($) => $.stats.activity) },
          { label: t(($) => $.stats.last_active) },
        ]}
        gridTemplate={AGENT_GRID}
        rows={agentRows}
        empty={t(($) => $.empty)}
        onExport={() =>
          downloadCsv(t(($) => $.stats.agents_title), [
            [
              t(($) => $.stats.rank),
              t(($) => $.usage.table.name),
              t(($) => $.agents.workspace),
              t(($) => $.agents.owner),
              t(($) => $.stats.tasks_window, { n: days }),
              t(($) => $.stats.workload),
              t(($) => $.stats.score),
              t(($) => $.stats.last_active),
            ],
            ...rankedAgents.map((agent, index) => [
              String(index + 1),
              agent.name,
              agent.workspace_name,
              agent.owner_name ?? "",
              String(agent.tasks),
              `${agent.running_count}/${agent.queued_count}`,
              String(agentActivityScore(agent)),
              agent.last_active_at ?? "",
            ]),
          ])
        }
      />

      {/* 4. Issue report: backlog shape + throughput */}
      <SectionTitle index={0} title={t(($) => $.stats.issues_report)} />
      <div className="grid gap-4 lg:grid-cols-4">
        <DistributionCard
          title={t(($) => $.stats.issue_status)}
          rows={stats.issue_status}
          empty={t(($) => $.empty)}
        />
        <DistributionCard
          title={t(($) => $.stats.issue_priority)}
          rows={stats.issue_priority}
          empty={t(($) => $.empty)}
        />
        <div className="lg:col-span-2">
          <BigChart index={3} title={t(($) => $.stats.throughput)}>
            <UsageThroughputChart data={throughput} />
          </BigChart>
        </div>
      </div>

      {/* 5. Project + contributor rankings */}
      <RankingCard
        index={2}
        title={t(($) => $.stats.projects)}
        hint={t(($) => $.stats.projects_hint)}
        columns={[
          { label: t(($) => $.stats.rank) },
          { label: t(($) => $.stats.project) },
          { label: t(($) => $.agents.workspace) },
          { label: t(($) => $.stats.issues), align: "right" },
          { label: t(($) => $.stats.done), align: "right" },
          { label: t(($) => $.stats.open), align: "right" },
          { label: t(($) => $.stats.progress) },
        ]}
        gridTemplate={PROJECT_GRID}
        rows={projectRows}
        empty={t(($) => $.empty)}
        onExport={() =>
          downloadCsv(t(($) => $.stats.projects), [
            [
              t(($) => $.stats.rank),
              t(($) => $.stats.project),
              t(($) => $.agents.workspace),
              t(($) => $.stats.issues),
              t(($) => $.stats.done),
              t(($) => $.stats.open),
            ],
            ...stats.projects.map((project, index) => [
              String(index + 1),
              project.title || project.project_id,
              project.workspace_name,
              String(project.issues),
              String(project.done),
              String(project.open),
            ]),
          ])
        }
      />

      <RankingCard
        index={3}
        title={t(($) => $.stats.contributors)}
        hint={t(($) => $.stats.contributors_hint, { n: days })}
        columns={[
          { label: t(($) => $.stats.rank) },
          { label: t(($) => $.users.name) },
          { label: t(($) => $.stats.issues), align: "right" },
          { label: t(($) => $.stats.comments), align: "right" },
          { label: t(($) => $.stats.total), align: "right" },
        ]}
        gridTemplate={CONTRIBUTOR_GRID}
        rows={contributorRows}
        empty={t(($) => $.empty)}
        onExport={() =>
          downloadCsv(t(($) => $.stats.contributors), [
            [
              t(($) => $.stats.rank),
              t(($) => $.users.name),
              t(($) => $.stats.issues),
              t(($) => $.stats.comments),
              t(($) => $.stats.total),
            ],
            ...stats.top_creators.map((creator, index) => [
              String(index + 1),
              creator.name || creator.email,
              String(creator.issues),
              String(creator.comments),
              String(creator.issues + creator.comments),
            ]),
          ])
        }
      />

      {/* 6. Fleet, client and version adoption */}
      <SectionTitle index={1} title={t(($) => $.stats.infra_title)} />
      <div className="grid gap-4 lg:grid-cols-3">
        <DistributionCard
          title={t(($) => $.stats.runtime_providers)}
          rows={runtimeProviders.map((row) => ({ key: row.key, count: row.count }))}
          secondary={(key) => {
            const row = runtimeProviders.find((item) => item.key === key);
            return row ? t(($) => $.stats.online_count, { n: row.online }) : "";
          }}
          empty={t(($) => $.empty)}
        />
        <DistributionCard
          title={t(($) => $.stats.runtime_modes)}
          rows={runtimeModes}
          empty={t(($) => $.empty)}
        />
        <DistributionCard
          title={t(($) => $.stats.agent_status)}
          rows={agentStatuses}
          empty={t(($) => $.empty)}
        />
        <DistributionCard
          title={t(($) => $.stats.cli_versions)}
          rows={cliVersions}
          empty={t(($) => $.empty)}
        />
        <DistributionCard
          title={t(($) => $.usage.clients_os)}
          rows={usage.clients.os}
          empty={t(($) => $.empty)}
        />
        <DistributionCard
          title={t(($) => $.usage.clients_versions)}
          rows={usage.clients.versions}
          empty={t(($) => $.empty)}
        />
      </div>

      {/* 7. Usage report: trends + leaderboards */}
      <SectionTitle index={2} title={t(($) => $.stats.usage_title)} />
      <div className="grid gap-4 lg:grid-cols-2">
        <BigChart index={0} title={t(($) => $.usage.chart.tasks)}>
          <UsageTasksChart data={tasks} />
        </BigChart>
        <BigChart index={1} title={t(($) => $.usage.chart.runtime)}>
          <UsageRuntimeChart data={trend} />
        </BigChart>
        <BigChart index={2} title={t(($) => $.usage.chart.tokens)}>
          <UsageTokensChart data={trend} />
        </BigChart>
        <BigChart index={3} title={t(($) => $.usage.chart.growth)}>
          <UsageGrowthChart data={growth} />
        </BigChart>
      </div>

      <div className="grid gap-4 lg:grid-cols-3">
        <MiniLeaderboard
          title={t(($) => $.usage.by_model)}
          empty={t(($) => $.empty)}
          rows={usage.by_model.map((row) => ({
            key: `${row.provider}/${row.model}`,
            name: row.model,
            meta: row.provider,
            value: formatAdminCompact(row.total_tokens),
          }))}
        />
        <MiniLeaderboard
          title={t(($) => $.usage.by_runtime)}
          empty={t(($) => $.empty)}
          rows={[...usage.by_runtime]
            .sort((a, b) => b.total_tokens - a.total_tokens)
            .map((row) => ({
              key: row.runtime_id,
              name: row.name || row.runtime_id,
              meta: [row.provider, row.workspace_name].filter(Boolean).join(" · "),
              value: formatAdminCompact(row.total_tokens),
            }))}
        />
        <MiniLeaderboard
          title={t(($) => $.usage.by_project)}
          empty={t(($) => $.empty)}
          rows={[...usage.by_project]
            .sort((a, b) => b.total_tokens - a.total_tokens)
            .map((row) => ({
              key: row.project_id,
              name: row.name || row.project_id,
              meta: row.workspace_name,
              value: formatAdminCompact(row.total_tokens),
            }))}
        />
        <MiniLeaderboard
          title={t(($) => $.usage.failure_reasons)}
          empty={t(($) => $.empty)}
          rows={usage.failure_reasons.map((row) => ({
            key: row.reason,
            name: row.reason,
            value: formatAdminCompact(row.count),
          }))}
        />
      </div>
    </div>
  );
}

function Rank({ index }: { index: number }) {
  const medal = MEDALS[index];
  if (medal) {
    return (
      <span
        className={cn(
          "inline-flex size-6 items-center justify-center rounded-full text-caption font-semibold tabular-nums",
          medal,
        )}
      >
        {index + 1}
      </span>
    );
  }
  return <span className="text-muted-foreground tabular-nums">{index + 1}</span>;
}

function Num({ v }: { v: number }) {
  return <span className="text-right tabular-nums">{v}</span>;
}

function ActivityBar({
  fraction,
  label,
  color,
}: {
  fraction: number;
  label: string;
  color: string;
}) {
  return (
    <div className="flex items-center gap-2">
      <div className="h-1.5 min-w-6 flex-1 overflow-hidden rounded-full bg-muted">
        <div
          className={cn("h-full rounded-full", color)}
          style={{ width: `${Math.round(fraction * 100)}%` }}
        />
      </div>
      <span className="w-12 shrink-0 text-right text-caption tabular-nums text-muted-foreground">
        {label}
      </span>
    </div>
  );
}

function SectionTitle({ title, index }: { title: string; index: number }) {
  return (
    <h2 className="mt-2 flex items-center gap-2 border-b border-border pb-2 text-title-sm font-semibold">
      <span className={cn("h-4 w-1.5 rounded-full", accent(index).bar)} />
      {title}
    </h2>
  );
}

function StatCard({
  title,
  icon,
  index,
  children,
}: {
  title: string;
  icon: ReactNode;
  index: number;
  children: ReactNode;
}) {
  return (
    <Card>
      <CardHeader className="flex flex-row items-center gap-2">
        <span
          className={cn(
            "flex size-7 shrink-0 items-center justify-center rounded-md",
            accent(index).chip,
          )}
        >
          {icon}
        </span>
        <CardTitle className="text-title-sm font-medium">{title}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-2 text-body">{children}</CardContent>
    </Card>
  );
}

function StatRow({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex items-baseline justify-between gap-4">
      <span className="min-w-0 truncate text-muted-foreground">{label}</span>
      <span className="shrink-0 font-mono tabular-nums">{value}</span>
    </div>
  );
}

function DistributionCard({
  title,
  rows,
  secondary,
  empty,
}: {
  title: string;
  rows: Array<{ key: string; count: number }>;
  secondary?: (key: string) => string;
  empty: string;
}) {
  const max = rows.reduce((top, row) => Math.max(top, row.count), 0);
  const pager = usePager(rows.length);
  const visibleRows = rows.slice(pager.start, pager.to);
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-title-sm font-medium">{title}</CardTitle>
      </CardHeader>
      <CardContent>
        {rows.length === 0 ? (
          <p className="py-4 text-body text-muted-foreground">{empty}</p>
        ) : (
          <>
            <ul className="flex flex-col gap-2.5">
              {visibleRows.map((row, i) => {
                const tone = accent(pager.start + i);
                return (
                  <li key={row.key} className="flex flex-col gap-1">
                    <div className="flex items-baseline justify-between gap-3 text-body">
                      <span className="min-w-0 truncate" title={row.key}>
                        {row.key}
                      </span>
                      <span className="shrink-0 font-mono tabular-nums">
                        <span className={tone.text}>{row.count}</span>
                        {secondary ? (
                          <span className="ml-2 text-caption text-muted-foreground">
                            {secondary(row.key)}
                          </span>
                        ) : null}
                      </span>
                    </div>
                    <div className="h-1.5 overflow-hidden rounded-full bg-muted">
                      <div
                        className={cn("h-full rounded-full", tone.bar)}
                        style={{ width: `${activityFraction(row.count, max) * 100}%` }}
                      />
                    </div>
                  </li>
                );
              })}
            </ul>
            <Pager
              total={rows.length}
              page={pager.page}
              pageCount={pager.pageCount}
              from={pager.from}
              to={pager.to}
              pageSize={pager.pageSize}
              onPage={pager.setPage}
              onPageSize={pager.setPageSize}
              always={false}
            />
          </>
        )}
      </CardContent>
    </Card>
  );
}

function RankingCard({
  title,
  hint,
  index,
  columns,
  gridTemplate,
  rows,
  empty,
  onExport,
}: {
  title: string;
  hint: string;
  index: number;
  columns: RankColumn[];
  gridTemplate: string;
  rows: Array<{ key: string; cells: ReactNode[] }>;
  empty: string;
  onExport: () => void;
}) {
  const { t } = useT("admin");
  const pager = usePager(rows.length);
  const visibleRows = rows.slice(pager.start, pager.to);
  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <CardTitle className="flex items-center gap-2 text-title-sm font-medium">
            <span className={cn("h-3.5 w-1.5 rounded-full", accent(index).bar)} />
            {title}
          </CardTitle>
          <p className="mt-1 text-caption text-muted-foreground">{hint}</p>
        </div>
        {rows.length > 0 ? (
          <Button size="sm" variant="ghost" onClick={onExport}>
            <Download />
            {t(($) => $.usage.export_csv)}
          </Button>
        ) : null}
      </CardHeader>
      <CardContent>
        {rows.length === 0 ? (
          <p className="py-4 text-body text-muted-foreground">{empty}</p>
        ) : (
          <>
            <div className="overflow-x-auto">
              <div className="min-w-[64rem]">
                <div
                  className="grid items-center gap-3 px-3 py-2 text-caption text-muted-foreground"
                  style={{ gridTemplateColumns: gridTemplate }}
                >
                  {columns.map((column) => (
                    <span
                      key={column.label}
                      className={cn(
                        "truncate",
                        column.align === "right" && "text-right",
                      )}
                    >
                      {column.label}
                    </span>
                  ))}
                </div>
                {visibleRows.map((row) => (
                  <div
                    key={row.key}
                    className="grid items-center gap-3 border-t border-border px-3 py-2 text-body"
                    style={{ gridTemplateColumns: gridTemplate }}
                  >
                    {row.cells.map((cell, index) => (
                      <div
                        key={index}
                        className={cn(
                          "min-w-0",
                          columns[index]?.align === "right" && "text-right",
                        )}
                      >
                        {cell}
                      </div>
                    ))}
                  </div>
                ))}
              </div>
            </div>
            <Pager
              total={rows.length}
              page={pager.page}
              pageCount={pager.pageCount}
              from={pager.from}
              to={pager.to}
              pageSize={pager.pageSize}
              onPage={pager.setPage}
              onPageSize={pager.setPageSize}
              always
            />
          </>
        )}
      </CardContent>
    </Card>
  );
}

function BigKpi({
  label,
  value,
  icon,
  index,
}: {
  label: string;
  value: string;
  icon: ReactNode;
  index: number;
}) {
  return (
    <Card>
      <CardContent className="flex items-center gap-3 py-5">
        <span
          className={cn(
            "flex size-9 shrink-0 items-center justify-center rounded-lg [&_svg]:size-4",
            accent(index).chip,
          )}
        >
          {icon}
        </span>
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="truncate text-label text-muted-foreground">{label}</span>
          <span className="truncate text-title font-semibold tabular-nums" title={value}>
            {value}
          </span>
        </div>
      </CardContent>
    </Card>
  );
}

function BigChart({ title, children, index }: { title: string; children: ReactNode; index: number }) {
  return (
    <Card>
      <CardHeader className="flex flex-row items-center gap-2">
        <span className={cn("h-3.5 w-1.5 rounded-full", accent(index).bar)} />
        <CardTitle className="text-title-sm font-medium">{title}</CardTitle>
      </CardHeader>
      <CardContent>{children}</CardContent>
    </Card>
  );
}

function MiniLeaderboard({
  title,
  rows,
  empty,
}: {
  title: string;
  rows: Array<{ key: string; name: string; meta?: string; value: string }>;
  empty: string;
}) {
  const pager = usePager(rows.length);
  const visibleRows = rows.slice(pager.start, pager.to);
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-title-sm font-medium">{title}</CardTitle>
      </CardHeader>
      <CardContent>
        {rows.length === 0 ? (
          <p className="py-4 text-body text-muted-foreground">{empty}</p>
        ) : (
          <>
            <ol className="flex flex-col gap-2 text-body">
              {visibleRows.map((row, index) => (
                <li
                  key={row.key}
                  className="flex items-baseline justify-between gap-4"
                >
                  <span className="min-w-0 truncate">
                    <span
                      className={cn(
                        "mr-2 font-semibold tabular-nums",
                        index < 3
                          ? accent(pager.start + index).text
                          : "text-muted-foreground",
                      )}
                    >
                      {pager.start + index + 1}.
                    </span>
                    {row.name}
                    {row.meta ? (
                      <span className="ml-2 text-caption text-muted-foreground">
                        {row.meta}
                      </span>
                    ) : null}
                  </span>
                  <span className="shrink-0 font-mono tabular-nums">{row.value}</span>
                </li>
              ))}
            </ol>
            <Pager
              total={rows.length}
              page={pager.page}
              pageCount={pager.pageCount}
              from={pager.from}
              to={pager.to}
              pageSize={pager.pageSize}
              onPage={pager.setPage}
              onPageSize={pager.setPageSize}
              always={false}
            />
          </>
        )}
      </CardContent>
    </Card>
  );
}
