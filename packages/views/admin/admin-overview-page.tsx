"use client";

import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, ShieldCheck } from "@multica/ui/icons";
import { adminUsageOptions, type AdminUsage } from "@multica/core/admin";
import { paths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { AdminError, AdminLoading } from "./components/admin-states";
import {
  UsageClientsChart,
  UsageGrowthChart,
  UsageRuntimeChart,
  UsageTasksChart,
  UsageTokensChart,
} from "./components/usage-charts";
import {
  formatAdminCompact,
  formatAdminDateTime,
  formatAdminDayLabel,
  formatAdminDuration,
  formatAdminPercent,
} from "./format";

const REFRESH_MS = 60 * 1000;

/**
 * Wall-display variant of the platform usage view: same read-only payload,
 * larger type, charts side by side, and a fixed refresh interval so a screen
 * left on in an office keeps itself current without interaction.
 *
 * The route guard lives in the web route (apps/web/app/admin/overview); the
 * backend re-checks super-admin on every refresh, so an expired session
 * surfaces as an error state rather than stale numbers.
 */
export function AdminOverviewPage({ days = 30 }: { days?: number }) {
  const { t } = useT("admin");
  const { data, isLoading, isError } = useQuery({
    ...adminUsageOptions(days),
    refetchInterval: REFRESH_MS,
  });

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

  return <OverviewContent usage={data!} days={days} />;
}

function OverviewContent({ usage, days }: { usage: AdminUsage; days: number }) {
  const { t } = useT("admin");
  const kpis = usage.kpis;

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
    // Bounded height + internal scroll for the same reason as the console:
    // the web root layout keeps <body> at `overflow-hidden`.
    // Bounded height + internal scroll. `[&>*]:shrink-0` stops a tall card from
    // being shrunk below its content: <Card> is `overflow-hidden`, so its
    // automatic minimum flex size is 0 inside this `flex h-svh flex-col` root.
    <div className="relative flex h-svh flex-col gap-6 overflow-y-auto bg-background px-8 pt-6 pb-10 [&>*]:shrink-0">
      <header className="flex flex-wrap items-center justify-between gap-4">
        <div className="flex items-center gap-3">
          <span className="flex size-11 items-center justify-center rounded-xl bg-primary/10 text-primary">
            <ShieldCheck className="size-6" />
          </span>
          <div>
            <h1 className="text-display-sm font-semibold">{t(($) => $.overview.title)}</h1>
            <p className="text-body text-muted-foreground">
              {t(($) => $.overview.subtitle, { n: days })}
            </p>
          </div>
        </div>
        <div className="flex items-center gap-4">
          <div className="text-right">
            <p className="text-caption text-muted-foreground">
              {t(($) => $.overview.updated_at)}
            </p>
            <p className="text-body tabular-nums">
              {formatAdminDateTime(usage.generated_at)}
            </p>
          </div>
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

      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <BigKpi label={t(($) => $.usage.kpi.tasks)} value={formatAdminCompact(kpis.tasks)} />
        <BigKpi label={t(($) => $.usage.kpi.tokens)} value={formatAdminCompact(kpis.total_tokens)} />
        <BigKpi
          label={t(($) => $.usage.kpi.tokens_io)}
          value={`${formatAdminCompact(kpis.input_tokens)} / ${formatAdminCompact(kpis.output_tokens)}`}
        />
        <BigKpi label={t(($) => $.usage.kpi.runtime)} value={formatAdminDuration(kpis.runtime_seconds)} />
        <BigKpi
          label={t(($) => $.usage.kpi.avg_duration)}
          value={formatAdminDuration(kpis.tasks > 0 ? kpis.runtime_seconds / kpis.tasks : 0)}
        />
        <BigKpi
          label={t(($) => $.usage.kpi.success_rate)}
          value={formatAdminPercent(kpis.tasks > 0 ? 1 - kpis.fail_rate : 0)}
        />
        <BigKpi label={t(($) => $.usage.kpi.active_workspaces)} value={formatAdminCompact(kpis.active_workspaces)} />
        <BigKpi label={t(($) => $.usage.kpi.active_users)} value={formatAdminCompact(kpis.active_users)} />
        <BigKpi
          label={t(($) => $.usage.kpi.fail_rate)}
          value={formatAdminPercent(kpis.fail_rate)}
        />
        <BigKpi
          label={t(($) => $.usage.kpi.runtimes)}
          value={`${kpis.online_runtimes} / ${kpis.total_runtimes}`}
        />
        <BigKpi
          label={t(($) => $.usage.active.retention)}
          value={formatAdminPercent(usage.active.retention_7d)}
        />
      </div>

      <div className="grid gap-4 lg:grid-cols-2">
        <BigChart title={t(($) => $.usage.chart.tokens)}>
          <UsageTokensChart data={trend} />
        </BigChart>
        <BigChart title={t(($) => $.usage.chart.tasks)}>
          <UsageTasksChart data={tasks} />
        </BigChart>
        <BigChart title={t(($) => $.usage.chart.runtime)}>
          <UsageRuntimeChart data={trend} />
        </BigChart>
        <BigChart title={t(($) => $.usage.chart.growth)}>
          <UsageGrowthChart data={growth} />
        </BigChart>
        <BigChart title={t(($) => $.usage.chart.clients)}>
          <UsageClientsChart data={clients} />
        </BigChart>
        <BigChart title={t(($) => $.usage.by_workspace)}>
          <ol className="flex flex-col gap-2">
            {usage.by_workspace.length === 0 ? (
              <li className="py-4 text-body text-muted-foreground">
                {t(($) => $.empty)}
              </li>
            ) : (
              usage.by_workspace.map((row, index) => (
                <li
                  key={row.workspace_id}
                  className="flex items-baseline justify-between gap-4 text-body"
                >
                  <span className="min-w-0 truncate">
                    <span className="mr-2 text-muted-foreground tabular-nums">
                      {index + 1}.
                    </span>
                    {row.name || row.slug}
                  </span>
                  <span className="shrink-0 font-mono tabular-nums">
                    {formatAdminCompact(row.total_tokens)}
                  </span>
                </li>
              ))
            )}
          </ol>
        </BigChart>
        <BigChart title={t(($) => $.usage.by_agent)}>
          <ol className="flex flex-col gap-2">
            {usage.by_agent.length === 0 ? (
              <li className="py-4 text-body text-muted-foreground">
                {t(($) => $.empty)}
              </li>
            ) : (
              [...usage.by_agent]
                .sort((a, b) => b.runtime_seconds - a.runtime_seconds)
                .map((row, index) => (
                  <li
                    key={row.agent_id}
                    className="flex items-baseline justify-between gap-4 text-body"
                  >
                    <span className="min-w-0 truncate">
                      <span className="mr-2 text-muted-foreground tabular-nums">
                        {index + 1}.
                      </span>
                      {row.name}
                      <span className="ml-2 text-caption text-muted-foreground">
                        {row.workspace_name}
                      </span>
                    </span>
                    <span className="shrink-0 font-mono tabular-nums">
                      {formatAdminDuration(row.runtime_seconds)}
                      <span className="ml-2 text-muted-foreground">
                        {row.tasks}
                      </span>
                    </span>
                  </li>
                ))
            )}
          </ol>
        </BigChart>
        <BigChart title={t(($) => $.usage.by_project)}>
          <ol className="flex flex-col gap-2">
            {usage.by_project.length === 0 ? (
              <li className="py-4 text-body text-muted-foreground">
                {t(($) => $.empty)}
              </li>
            ) : (
              [...usage.by_project]
                .sort((a, b) => b.runtime_seconds - a.runtime_seconds)
                .map((row, index) => (
                  <li
                    key={row.project_id}
                    className="flex items-baseline justify-between gap-4 text-body"
                  >
                    <span className="min-w-0 truncate">
                      <span className="mr-2 text-muted-foreground tabular-nums">
                        {index + 1}.
                      </span>
                      {row.name || row.project_id}
                      <span className="ml-2 text-caption text-muted-foreground">
                        {row.workspace_name}
                      </span>
                    </span>
                    <span className="shrink-0 font-mono tabular-nums">
                      {formatAdminDuration(
                        row.tasks > 0 ? row.runtime_seconds / row.tasks : 0,
                      )}
                      <span className="ml-2 text-muted-foreground">
                        {row.tasks}
                      </span>
                    </span>
                  </li>
                ))
            )}
          </ol>
        </BigChart>
        <BigChart title={t(($) => $.usage.active_title)}>
          <ol className="flex flex-col gap-2 text-body">
            <li className="flex items-baseline justify-between gap-4">
              <span className="text-muted-foreground">
                {t(($) => $.usage.active.dau)}
              </span>
              <span className="font-mono tabular-nums">
                {formatAdminCompact(usage.active.dau)}
              </span>
            </li>
            <li className="flex items-baseline justify-between gap-4">
              <span className="text-muted-foreground">
                {t(($) => $.usage.active.wau)}
              </span>
              <span className="font-mono tabular-nums">
                {formatAdminCompact(usage.active.wau)}
              </span>
            </li>
            <li className="flex items-baseline justify-between gap-4">
              <span className="text-muted-foreground">
                {t(($) => $.usage.active.mau)}
              </span>
              <span className="font-mono tabular-nums">
                {formatAdminCompact(usage.active.mau)}
              </span>
            </li>
            <li className="flex items-baseline justify-between gap-4">
              <span className="text-muted-foreground">
                {t(($) => $.usage.active.retention)}
              </span>
              <span className="font-mono tabular-nums">
                {formatAdminPercent(usage.active.retention_7d)}
              </span>
            </li>
          </ol>
        </BigChart>
      </div>
    </div>
  );
}

function BigKpi({ label, value }: { label: string; value: string }) {
  return (
    <Card>
      <CardContent className="flex flex-col gap-1 py-5">
        <span className="text-label text-muted-foreground">{label}</span>
        <span className="truncate text-display font-semibold tabular-nums" title={value}>
          {value}
        </span>
      </CardContent>
    </Card>
  );
}

function BigChart({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-title-sm font-medium">{title}</CardTitle>
      </CardHeader>
      <CardContent>{children}</CardContent>
    </Card>
  );
}
