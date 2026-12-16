"use client";

import { useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { BarChart3, Download, Maximize2 } from "@multica/ui/icons";
import { adminUsageOptions, type AdminUsage } from "@multica/core/admin";
import { paths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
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
import { downloadCsv } from "../csv";
import { AdminError, AdminLoading } from "./admin-states";
import {
  UsageClientsChart,
  UsageGrowthChart,
  UsageRuntimeChart,
  UsageTasksChart,
  UsageTokensChart,
} from "./usage-charts";
import {
  formatAdminCompact,
  formatAdminDayLabel,
  formatAdminDuration,
  formatAdminPercent,
} from "../format";

const RANGE_OPTIONS = [7, 30, 90] as const;

/**
 * Platform usage. Every figure is derived read-only on the server from
 * task_usage_hourly / agent_task_queue / client_usage_daily / base tables — no
 * new write path, no schema change.
 */
export function UsageTab() {
  const { t } = useT("admin");
  const [days, setDays] = useState<number>(30);
  const { data, isLoading, isError } = useQuery(adminUsageOptions(days));

  if (isLoading) return <AdminLoading />;
  if (isError) return <AdminError message={t(($) => $.error)} />;

  return <UsageContent usage={data!} days={days} onDaysChange={setDays} />;
}

function UsageContent({
  usage,
  days,
  onDaysChange,
}: {
  usage: AdminUsage;
  days: number;
  onDaysChange: (days: number) => void;
}) {
  const { t } = useT("admin");
  const kpis = usage.kpis;
  const active = usage.active;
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
  const clients = usage.clients.daily.map((point) => ({
    ...point,
    label: formatAdminDayLabel(point.date),
  }));

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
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
          render={<AppLink href={paths.adminStats()} />}
        >
          <BarChart3 />
          {t(($) => $.stats.enter)}
        </Button>
        <Button
          size="sm"
          variant="outline"
          nativeButton={false}
          render={<AppLink href={paths.adminOverview()} />}
        >
          <Maximize2 />
          {t(($) => $.usage.fullscreen)}
        </Button>
      </div>

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Kpi label={t(($) => $.usage.kpi.tasks)} value={formatAdminCompact(kpis.tasks)} />
        <Kpi
          label={t(($) => $.usage.kpi.fail_rate)}
          value={formatAdminPercent(kpis.fail_rate)}
          hint={t(($) => $.usage.kpi.failures_hint, {
            n: formatAdminCompact(kpis.failures),
          })}
        />
        <Kpi
          label={t(($) => $.usage.kpi.success_rate)}
          value={formatAdminPercent(kpis.tasks > 0 ? 1 - kpis.fail_rate : 0)}
        />
        <Kpi label={t(($) => $.usage.kpi.runtime)} value={formatAdminDuration(kpis.runtime_seconds)} />
        <Kpi
          label={t(($) => $.usage.kpi.avg_duration)}
          value={formatAdminDuration(kpis.tasks > 0 ? kpis.runtime_seconds / kpis.tasks : 0)}
        />
        <Kpi label={t(($) => $.usage.kpi.tokens)} value={formatAdminCompact(kpis.total_tokens)} />
        <Kpi
          label={t(($) => $.usage.kpi.tokens_io)}
          value={`${formatAdminCompact(kpis.input_tokens)} / ${formatAdminCompact(kpis.output_tokens)}`}
        />
        <Kpi label={t(($) => $.usage.kpi.active_workspaces)} value={formatAdminCompact(kpis.active_workspaces)} />
        <Kpi label={t(($) => $.usage.kpi.active_users)} value={formatAdminCompact(kpis.active_users)} />
        <Kpi
          label={t(($) => $.usage.kpi.runtimes)}
          value={`${kpis.online_runtimes} / ${kpis.total_runtimes}`}
        />
      </div>

      <ChartCard title={t(($) => $.usage.chart.tokens)}>
        <UsageTokensChart data={trend} />
      </ChartCard>
      <ChartCard title={t(($) => $.usage.chart.tasks)}>
        <UsageTasksChart data={tasks} />
      </ChartCard>
      <ChartCard title={t(($) => $.usage.chart.runtime)}>
        <UsageRuntimeChart data={trend} />
      </ChartCard>
      <ChartCard title={t(($) => $.usage.chart.growth)}>
        <UsageGrowthChart data={growth} />
      </ChartCard>
      <ChartCard title={t(($) => $.usage.chart.clients)}>
        <UsageClientsChart data={clients} />
      </ChartCard>

      <div className="grid gap-4 lg:grid-cols-2">
        <Leaderboard
          title={t(($) => $.usage.by_workspace)}
          headers={[
            t(($) => $.usage.table.name),
            t(($) => $.usage.table.tasks),
            t(($) => $.usage.table.avg_time),
            t(($) => $.usage.table.p95),
            t(($) => $.usage.table.wait),
            t(($) => $.usage.table.tokens),
          ]}
          rows={usage.by_workspace.map((row) => ({
            key: row.workspace_id,
            name: row.name || row.slug,
            meta: row.slug,
            cells: [
              String(row.tasks),
              formatAdminDuration(row.tasks > 0 ? row.runtime_seconds / row.tasks : 0),
              formatAdminDuration(row.p95_seconds),
              formatAdminDuration(row.avg_wait_seconds),
              formatAdminCompact(row.total_tokens),
            ],
          }))}
          empty={t(($) => $.empty)}
        />
        <Leaderboard
          title={t(($) => $.usage.by_agent)}
          headers={[
            t(($) => $.usage.table.name),
            t(($) => $.usage.table.runs),
            t(($) => $.usage.table.avg_time),
            t(($) => $.usage.table.p95),
            t(($) => $.usage.table.wait),
            t(($) => $.usage.table.tokens),
          ]}
          rows={[...usage.by_agent]
            .sort((a, b) => b.runtime_seconds - a.runtime_seconds)
            .map((row) => ({
              key: row.agent_id,
              name: row.name,
              meta: row.workspace_name,
              cells: [
                String(row.tasks),
                formatAdminDuration(row.tasks > 0 ? row.runtime_seconds / row.tasks : 0),
                formatAdminDuration(row.p95_seconds),
                formatAdminDuration(row.avg_wait_seconds),
                formatAdminCompact(row.total_tokens),
              ],
            }))}
          empty={t(($) => $.empty)}
        />
        <Leaderboard
          title={t(($) => $.usage.by_model)}
          headers={[
            t(($) => $.usage.table.model),
            t(($) => $.usage.table.tokens),
          ]}
          rows={usage.by_model.map((row) => ({
            key: `${row.provider}/${row.model}`,
            name: row.model,
            meta: row.provider,
            cells: [formatAdminCompact(row.total_tokens)],
          }))}
          empty={t(($) => $.empty)}
        />
        <Leaderboard
          title={t(($) => $.usage.by_project)}
          headers={[
            t(($) => $.usage.table.name),
            t(($) => $.usage.table.runs),
            t(($) => $.usage.table.avg_time),
            t(($) => $.usage.table.p95),
            t(($) => $.usage.table.wait),
            t(($) => $.usage.table.tokens),
          ]}
          rows={[...usage.by_project]
            .sort((a, b) => b.total_tokens - a.total_tokens)
            .map((row) => ({
              key: row.project_id,
              name: row.name || row.project_id,
              meta: row.workspace_name,
              cells: [
                String(row.tasks),
                formatAdminDuration(row.tasks > 0 ? row.runtime_seconds / row.tasks : 0),
                formatAdminDuration(row.p95_seconds),
                formatAdminDuration(row.avg_wait_seconds),
                formatAdminCompact(row.total_tokens),
              ],
            }))}
          empty={t(($) => $.empty)}
        />
        <Leaderboard
          title={t(($) => $.usage.by_runtime)}
          headers={[
            t(($) => $.usage.table.name),
            t(($) => $.usage.table.tasks),
            t(($) => $.usage.table.avg_time),
            t(($) => $.usage.table.p95),
            t(($) => $.usage.table.wait),
            t(($) => $.usage.table.tokens),
          ]}
          rows={usage.by_runtime.map((row) => ({
            key: row.runtime_id,
            name: row.name || row.runtime_id,
            meta: [row.provider, row.workspace_name].filter(Boolean).join(" · "),
            cells: [
              String(row.tasks),
              formatAdminDuration(row.tasks > 0 ? row.runtime_seconds / row.tasks : 0),
              formatAdminDuration(row.p95_seconds),
              formatAdminDuration(row.avg_wait_seconds),
              formatAdminCompact(row.total_tokens),
            ],
          }))}
          empty={t(($) => $.empty)}
        />
        <Leaderboard
          title={t(($) => $.usage.failure_reasons)}
          headers={[t(($) => $.usage.table.reason), t(($) => $.usage.table.count)]}
          rows={usage.failure_reasons.map((row) => ({
            key: row.reason,
            name: row.reason,
            cells: [formatAdminCompact(row.count)],
          }))}
          empty={t(($) => $.empty)}
        />
        <Leaderboard
          title={t(($) => $.usage.runtime_fleet)}
          headers={[
            t(($) => $.usage.table.provider),
            t(($) => $.usage.table.online),
            t(($) => $.usage.table.count),
          ]}
          rows={usage.runtime_fleet.map((row) => ({
            key: row.provider,
            name: row.provider,
            cells: [
              `${row.online}`,
              formatAdminCompact(row.total),
            ],
          }))}
          empty={t(($) => $.empty)}
        />
      </div>

      <div className="grid gap-4 lg:grid-cols-3">
        <BreakdownList
          title={t(($) => $.usage.clients_os)}
          rows={usage.clients.os}
          empty={t(($) => $.empty)}
        />
        <BreakdownList
          title={t(($) => $.usage.clients_versions)}
          rows={usage.clients.versions}
          empty={t(($) => $.empty)}
        />
        <Card>
          <CardHeader>
            <CardTitle className="text-body font-medium">
              {t(($) => $.usage.instance_totals)}
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-2 text-body">
            <TotalRow label={t(($) => $.usage.kpi.total_workspaces)} value={kpis.total_workspaces} />
            <TotalRow label={t(($) => $.usage.kpi.total_users)} value={kpis.total_users} />
            <TotalRow label={t(($) => $.usage.kpi.total_issues)} value={kpis.total_issues} />
            <TotalRow label={t(($) => $.usage.kpi.total_agents)} value={kpis.total_agents} />
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle className="text-body font-medium">
              {t(($) => $.usage.active_title)}
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-2 text-body">
            <TextRow label={t(($) => $.usage.active.dau)} value={formatAdminCompact(active.dau)} />
            <TextRow label={t(($) => $.usage.active.wau)} value={formatAdminCompact(active.wau)} />
            <TextRow label={t(($) => $.usage.active.mau)} value={formatAdminCompact(active.mau)} />
            <TextRow
              label={t(($) => $.usage.active.retention)}
              value={formatAdminPercent(active.retention_7d)}
            />
            <span className="text-caption text-muted-foreground">
              {t(($) => $.usage.active.retention_hint, {
                returning: formatAdminCompact(active.returning_users),
                prev: formatAdminCompact(active.prev_week_users),
              })}
            </span>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}

function Kpi({
  label,
  value,
  hint,
}: {
  label: string;
  value: string;
  hint?: string;
}) {
  return (
    <Card>
      <CardContent className="flex flex-col gap-1 py-4">
        <span className="text-caption text-muted-foreground">{label}</span>
        <span className="truncate text-title font-medium" title={value}>
          {value}
        </span>
        {hint ? (
          <span className="truncate text-caption text-muted-foreground">{hint}</span>
        ) : null}
      </CardContent>
    </Card>
  );
}

function ChartCard({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-body font-medium">{title}</CardTitle>
      </CardHeader>
      <CardContent>{children}</CardContent>
    </Card>
  );
}

function Leaderboard({
  title,
  headers,
  rows,
  empty,
}: {
  title: string;
  headers: string[];
  rows: Array<{
    key: string;
    name: string;
    meta?: string;
    cells: string[];
  }>;
  empty: string;
}) {
  const { t } = useT("admin");
  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between gap-2">
        <CardTitle className="text-body font-medium">{title}</CardTitle>
        {rows.length > 0 ? (
          <Button
            size="sm"
            variant="ghost"
            onClick={() =>
              downloadCsv(title, [
                headers,
                ...rows.map((row) => [row.name, ...row.cells]),
              ])
            }
          >
            <Download />
            {t(($) => $.usage.export_csv)}
          </Button>
        ) : null}
      </CardHeader>
      <CardContent>
        {rows.length === 0 ? (
          <p className="py-4 text-body text-muted-foreground">{empty}</p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{headers[0]}</TableHead>
                {headers.slice(1).map((header) => (
                  <TableHead key={header} className="text-right">
                    {header}
                  </TableHead>
                ))}
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((row) => (
                <TableRow key={row.key}>
                  <TableCell>
                    <div className="min-w-0">
                      <div className="truncate font-medium">{row.name}</div>
                      {row.meta ? (
                        <div className="truncate text-caption text-muted-foreground">
                          {row.meta}
                        </div>
                      ) : null}
                    </div>
                  </TableCell>
                  {row.cells.map((cell, index) => (
                    <TableCell key={index} className="text-right tabular-nums">
                      {cell}
                    </TableCell>
                  ))}
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </CardContent>
    </Card>
  );
}

function BreakdownList({
  title,
  rows,
  empty,
}: {
  title: string;
  rows: Array<{ key: string; count: number }>;
  empty: string;
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-body font-medium">{title}</CardTitle>
      </CardHeader>
      <CardContent>
        {rows.length === 0 ? (
          <p className="py-4 text-body text-muted-foreground">{empty}</p>
        ) : (
          <dl className="flex flex-col gap-1.5 text-body">
            {rows.map((row) => (
              <div key={row.key} className="flex items-baseline justify-between gap-4">
                <dt className="min-w-0 truncate text-muted-foreground">{row.key}</dt>
                <dd className="shrink-0 font-mono tabular-nums">
                  {formatAdminCompact(row.count)}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </CardContent>
    </Card>
  );
}

function TotalRow({ label, value }: { label: string; value: number }) {
  return (
    <div className="flex items-baseline justify-between gap-4">
      <span className="text-muted-foreground">{label}</span>
      <span className="font-mono tabular-nums">{formatAdminCompact(value)}</span>
    </div>
  );
}

function TextRow({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex items-baseline justify-between gap-4">
      <span className="text-muted-foreground">{label}</span>
      <span className="font-mono tabular-nums">{value}</span>
    </div>
  );
}
