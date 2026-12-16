"use client";

import { useMemo } from "react";
import { BarChart3 } from "@multica/ui/icons";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { KpiCard } from "../../runtimes/components/shared";
import { useT } from "../../i18n";
import { DailyFlowChart } from "../../runtimes/components/charts";
import {
  aggregateDailyFlow,
  computeFlowTotals,
  computeHumanWait,
  formatDuration,
  type FlowStageTotals,
  type HumanWaitTotals,
} from "../utils";
import { DurationNumberFlow } from "./dashboard-shared";

// Stage colours mirror DailyFlowChart so the breakdown bar and the trend chart
// mean the same thing by the same colour.
const STAGE_COLORS = {
  queue: "var(--chart-3)",
  wait: "var(--chart-4)",
  run: "var(--chart-1)",
} as const;

type StageKey = keyof typeof STAGE_COLORS;

/**
 * Flow ("需求流速") view: how much work got done, how long it waited versus
 * ran, and which stage of the lifecycle ate the time.
 *
 * Read top-down: the KPI row answers "how much / how slow", the stage split
 * answers "where did the time go" (the bottleneck), and the trend shows
 * whether either is moving.
 */
export function FlowTab({
  days,
  rows,
  humanWait,
  locales,
}: {
  days: number;
  rows: import("@multica/core/types").DashboardFlowDaily[];
  humanWait: import("@multica/core/types").DashboardHumanWait;
  locales?: Intl.LocalesArgument;
}) {
  const { t } = useT("usage");
  const lessThanMinuteLabel = t(($) => $.duration.less_than_minute);

  const totals = useMemo(() => computeFlowTotals(rows), [rows]);
  const dailyFlow = useMemo(() => aggregateDailyFlow(rows), [rows]);
  const humanTotals = useMemo(() => computeHumanWait(humanWait), [humanWait]);

  const fmt = (seconds: number) => formatDuration(seconds, lessThanMinuteLabel);

  return (
    <div className="space-y-5">
      <div className="grid grid-cols-1 divide-y rounded-lg border bg-card sm:grid-cols-2 sm:divide-x sm:divide-y-0 lg:grid-cols-4">
        <KpiCard
          label={t(($) => $.flow.kpi.throughput_label, { days })}
          value={
            <NumberFlow
              value={totals.completed}
              locales={locales}
              format={{ maximumFractionDigits: 0 }}
              aria-label={String(totals.completed)}
            />
          }
          hint={t(($) => $.flow.kpi.throughput_hint, {
            total: totals.taskCount,
          })}
        />
        <KpiCard
          label={t(($) => $.flow.kpi.wait_label, { days })}
          value={
            <DurationNumberFlow
              seconds={totals.avgWaitSeconds}
              lessThanMinuteLabel={lessThanMinuteLabel}
              locales={locales}
            />
          }
          hint={t(($) => $.flow.kpi.wait_hint)}
        />
        <KpiCard
          label={t(($) => $.flow.kpi.run_label, { days })}
          value={
            <DurationNumberFlow
              seconds={totals.avgRunSeconds}
              lessThanMinuteLabel={lessThanMinuteLabel}
              locales={locales}
            />
          }
          hint={t(($) => $.flow.kpi.run_hint)}
        />
        <KpiCard
          label={t(($) => $.flow.kpi.efficiency_label, { days })}
          value={
            <NumberFlow
              value={totals.efficiency}
              locales={locales}
              format={{ style: "percent", maximumFractionDigits: 0 }}
              aria-label={`${Math.round(totals.efficiency * 100)}%`}
            />
          }
          hint={t(($) => $.flow.kpi.efficiency_hint)}
        />
      </div>

      {totals.taskCount === 0 ? (
        <div className="flex flex-col items-center rounded-lg border border-dashed py-12 text-center">
          <BarChart3 className="h-6 w-6 text-faint-foreground" />
          <p className="mt-3 text-caption text-muted-foreground">
            {t(($) => $.flow.no_data)}
          </p>
        </div>
      ) : (
        <>
          <StageBreakdown totals={totals} fmt={fmt} />
          <div className="rounded-lg border bg-card p-4">
            <h4 className="mb-3 text-body font-semibold">
              {t(($) => $.flow.trend.title)}
            </h4>
            <div className="min-h-[240px]">
              <DailyFlowChart
                data={dailyFlow}
                formatY={(s) => fmt(s)}
                formatTooltip={(s) => fmt(s)}
              />
            </div>
          </div>
        </>
      )}

      <HumanWaitCard totals={humanTotals} locales={locales} />
    </div>
  );
}

/**
 * Where the time went: a 100%-stacked lifecycle bar plus a legend naming each
 * stage's total and share. The heaviest stage is emphasised and called out, so
 * "which stage is the bottleneck" is answered without arithmetic.
 */
function StageBreakdown({
  totals,
  fmt,
}: {
  totals: FlowStageTotals;
  fmt: (seconds: number) => string;
}) {
  const { t } = useT("usage");
  const stages: { key: StageKey; seconds: number }[] = [
    { key: "queue", seconds: totals.queueSeconds },
    { key: "wait", seconds: totals.waitSeconds },
    { key: "run", seconds: totals.runSeconds },
  ];
  const lead = totals.leadSeconds;
  const heaviest = stages.reduce((a, b) => (b.seconds > a.seconds ? b : a));

  return (
    <div className="rounded-lg border bg-card">
      <div className="border-b px-4 pt-4 pb-3">
        <h4 className="text-body font-semibold">
          {t(($) => $.flow.stages.title)}
        </h4>
        <p className="mt-1 text-caption text-muted-foreground">
          {t(($) => $.flow.stages.bottleneck, {
            stage: t(($) => $.flow.stages[heaviest.key]),
            pct: lead > 0 ? Math.round((heaviest.seconds / lead) * 100) : 0,
          })}
        </p>
      </div>
      <div className="space-y-3 p-4">
        <div className="flex h-2 w-full overflow-hidden rounded-full bg-muted">
          {stages.map((s) => (
            <div
              key={s.key}
              className="h-full transition-[width] duration-300 ease-out"
              style={{
                width: lead > 0 ? `${(s.seconds / lead) * 100}%` : "0%",
                backgroundColor: STAGE_COLORS[s.key],
              }}
            />
          ))}
        </div>
        <ul className="flex flex-wrap items-center gap-x-5 gap-y-2">
          {stages.map((s) => {
            const share = lead > 0 ? (s.seconds / lead) * 100 : 0;
            return (
              <li key={s.key} className="flex items-center gap-2">
                <span
                  aria-hidden
                  className="h-2 w-2 shrink-0 rounded-xs"
                  style={{ backgroundColor: STAGE_COLORS[s.key] }}
                />
                <span
                  className={`text-caption ${s.key === heaviest.key ? "font-medium text-foreground" : "text-muted-foreground"}`}
                >
                  {t(($) => $.flow.stages[s.key])}
                </span>
                <span className="text-caption tabular-nums text-muted-foreground">
                  {fmt(s.seconds)} · {share.toFixed(0)}%
                </span>
              </li>
            );
          })}
        </ul>
      </div>
    </div>
  );
}

/**
 * The human half of the wait: how long issues that left a tracked status in
 * the window had sat there waiting for a person — `in_review` (delivered,
 * awaiting confirmation) and `blocked` (external dependency). Separate from the
 * machine-stage card above because the population differs (issues, not tasks),
 * so mixing them into one denominator would compare unlike things.
 */
function HumanWaitCard({
  totals,
  locales,
}: {
  totals: HumanWaitTotals;
  locales?: Intl.LocalesArgument;
}) {
  const { t } = useT("usage");
  const lessThanMinuteLabel = t(($) => $.duration.less_than_minute);
  return (
    <div className="rounded-lg border bg-card">
      <div className="border-b px-4 pt-4 pb-3">
        <h4 className="text-body font-semibold">
          {t(($) => $.flow.human_wait.title)}
        </h4>
        <p className="mt-1 text-caption text-muted-foreground">
          {t(($) => $.flow.human_wait.caption)}
        </p>
      </div>
      {totals.hasData ? (
        <div className="grid grid-cols-1 divide-y sm:grid-cols-2 sm:divide-x sm:divide-y-0">
          <KpiCard
            label={t(($) => $.flow.human_wait.review_label)}
            value={
              <DurationNumberFlow
                seconds={totals.avgReviewSeconds}
                lessThanMinuteLabel={lessThanMinuteLabel}
                locales={locales}
              />
            }
            hint={t(($) => $.flow.human_wait.review_hint, {
              count: totals.reviewIssueCount,
            })}
          />
          <KpiCard
            label={t(($) => $.flow.human_wait.blocked_label)}
            value={
              <DurationNumberFlow
                seconds={totals.avgBlockedSeconds}
                lessThanMinuteLabel={lessThanMinuteLabel}
                locales={locales}
              />
            }
            hint={t(($) => $.flow.human_wait.blocked_hint, {
              count: totals.blockedIssueCount,
            })}
          />
        </div>
      ) : (
        <p className="px-4 py-6 text-caption text-muted-foreground">
          {t(($) => $.flow.human_wait.no_data)}
        </p>
      )}
    </div>
  );
}
