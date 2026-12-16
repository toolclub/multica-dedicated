import { useMemo } from "react";
import { BarChart, Bar, XAxis, YAxis, CartesianGrid } from "recharts";
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from "@multica/ui/components/ui/chart";
import { useT } from "../../../i18n";

// Three-segment stack of the task lifecycle, in the order the work moves
// through it: queue (waiting to be dispatched) at the bottom, wait
// (dispatched -> running, includes waiting_local_directory) in the middle,
// run (executing) on top. Colour families mirror the run/task charts: the
// executing segment is brand (`chart-1`), the two wait stages are muted
// (`chart-3` / `chart-4`) because they are the same question — time not
// spent working — split by where it went.
export interface DailyFlowData {
  date: string;
  label: string;
  queueSeconds: number;
  waitSeconds: number;
  runSeconds: number;
}

export function DailyFlowChart({
  data,
  formatY,
  formatTooltip,
}: {
  data: DailyFlowData[];
  // Caller passes a `formatDuration`-style fn so the chart stays UI-string
  // agnostic (the "< 1m" fallback label is localized by the parent).
  formatY: (seconds: number) => string;
  formatTooltip: (seconds: number) => string;
}) {
  const { t } = useT("usage");
  const stages = useMemo(
    () => ({
      queueSeconds: t(($) => $.flow.stages.queue),
      waitSeconds: t(($) => $.flow.stages.wait),
      runSeconds: t(($) => $.flow.stages.run),
    }),
    [t],
  );
  const config = useMemo(
    () =>
      ({
        queueSeconds: { label: stages.queueSeconds, color: "var(--chart-3)" },
        waitSeconds: { label: stages.waitSeconds, color: "var(--chart-4)" },
        runSeconds: { label: stages.runSeconds, color: "var(--chart-1)" },
      }) satisfies ChartConfig,
    [stages],
  );

  return (
    <ChartContainer config={config} className="aspect-[3/1] w-full">
      <BarChart data={data} margin={{ left: 0, right: 0, top: 4, bottom: 0 }}>
        <CartesianGrid vertical={false} />
        <XAxis
          dataKey="label"
          tickLine={false}
          axisLine={false}
          tickMargin={8}
          interval="preserveStartEnd"
        />
        <YAxis
          tickLine={false}
          axisLine={false}
          tickMargin={8}
          tickFormatter={(v: number) => formatY(v)}
          width="auto"
        />
        <ChartTooltip
          content={
            <ChartTooltipContent
              formatter={(value, name) =>
                typeof value === "number"
                  ? `${formatTooltip(value)} ${stages[name as keyof typeof stages] ?? name}`
                  : String(value)
              }
            />
          }
        />
        <Bar
          dataKey="queueSeconds"
          stackId="flow"
          fill="var(--color-queueSeconds)"
          radius={[0, 0, 0, 0]}
        />
        <Bar
          dataKey="waitSeconds"
          stackId="flow"
          fill="var(--color-waitSeconds)"
          radius={[0, 0, 0, 0]}
        />
        <Bar
          dataKey="runSeconds"
          stackId="flow"
          fill="var(--color-runSeconds)"
          radius={[3, 3, 0, 0]}
        />
      </BarChart>
    </ChartContainer>
  );
}
