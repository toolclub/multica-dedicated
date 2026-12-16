"use client";

import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  Line,
  LineChart,
  XAxis,
  YAxis,
} from "recharts";
import {
  ChartContainer,
  ChartLegend,
  ChartLegendContent,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from "@multica/ui/components/ui/chart";
import { formatAdminDuration, formatAdminDurationAxis } from "../format";

/**
 * Platform-usage charts. They intentionally do NOT reuse the workspace
 * dashboard's chart components: those are typed to workspace-scoped rows and
 * carry per-project/label logic this screen has no use for. These are thin
 * wrappers over recharts + the shared ChartContainer primitives, which is
 * enough for the platform view and keeps the admin module self-contained.
 *
 * Every series carries a pre-formatted `label` because the x-axis must show a
 * readable day while the underlying key stays a stable UTC date.
 */

/**
 * Colourful chart palette for the admin reports. These are fixed mid-tone hues
 * that read well on both light and dark surfaces; the theme's `--chart-*` ramp
 * is a single-hue blue scale, which is why every series looked monochrome.
 */
const CHART = {
  sky: "#0ea5e9",
  violet: "#8b5cf6",
  emerald: "#10b981",
  amber: "#f59e0b",
  rose: "#f43f5e",
  cyan: "#06b6d4",
  indigo: "#6366f1",
  fuchsia: "#d946ef",
} as const;

// --- Tokens ----------------------------------------------------------------

const tokensConfig = {
  input_tokens: { label: "Input", color: CHART.sky },
  output_tokens: { label: "Output", color: CHART.violet },
  cache_read_tokens: { label: "Cache read", color: CHART.emerald },
  cache_write_tokens: { label: "Cache write", color: CHART.amber },
} satisfies ChartConfig;

export function UsageTokensChart({
  data,
}: {
  data: Array<{
    label: string;
    input_tokens: number;
    output_tokens: number;
    cache_read_tokens: number;
    cache_write_tokens: number;
  }>;
}) {
  return (
    <ChartContainer config={tokensConfig} className="aspect-[3/1] w-full">
      <BarChart data={data} margin={{ left: 0, right: 0, top: 4, bottom: 0 }}>
        <CartesianGrid vertical={false} />
        <XAxis dataKey="label" tickLine={false} axisLine={false} tickMargin={8} interval="preserveStartEnd" />
        <YAxis tickLine={false} axisLine={false} tickMargin={8} width="auto" allowDecimals={false} />
        <ChartTooltip
          content={
            <ChartTooltipContent
              formatter={(value, name) => `${Number(value).toLocaleString()} ${name}`}
            />
          }
        />
        <ChartLegend content={<ChartLegendContent />} />
        {(["input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens"] as const).map(
          (key, index, keys) => (
            <Bar
              key={key}
              dataKey={key}
              stackId="tokens"
              fill={`var(--color-${key})`}
              radius={index === keys.length - 1 ? [3, 3, 0, 0] : [0, 0, 0, 0]}
            />
          ),
        )}
      </BarChart>
    </ChartContainer>
  );
}

// --- Tasks -----------------------------------------------------------------

const tasksConfig = {
  ok: { label: "Completed", color: CHART.emerald },
  failures: { label: "Failed", color: CHART.rose },
} satisfies ChartConfig;

export function UsageTasksChart({
  data,
}: {
  data: Array<{ label: string; ok: number; failures: number }>;
}) {
  return (
    <ChartContainer config={tasksConfig} className="aspect-[3/1] w-full">
      <BarChart data={data} margin={{ left: 0, right: 0, top: 4, bottom: 0 }}>
        <CartesianGrid vertical={false} />
        <XAxis dataKey="label" tickLine={false} axisLine={false} tickMargin={8} interval="preserveStartEnd" />
        <YAxis tickLine={false} axisLine={false} tickMargin={8} width="auto" allowDecimals={false} />
        <ChartTooltip content={<ChartTooltipContent />} />
        <ChartLegend content={<ChartLegendContent />} />
        <Bar dataKey="ok" stackId="tasks" fill="var(--color-ok)" radius={[0, 0, 0, 0]} />
        <Bar dataKey="failures" stackId="tasks" fill="var(--color-failures)" radius={[3, 3, 0, 0]} />
      </BarChart>
    </ChartContainer>
  );
}

// --- Run time --------------------------------------------------------------

const runtimeConfig = {
  runtime_seconds: { label: "Run time", color: CHART.violet },
} satisfies ChartConfig;

export function UsageRuntimeChart({
  data,
}: {
  data: Array<{ label: string; runtime_seconds: number }>;
}) {
  return (
    <ChartContainer config={runtimeConfig} className="aspect-[3/1] w-full">
      <AreaChart data={data} margin={{ left: 0, right: 0, top: 4, bottom: 0 }}>
        <CartesianGrid vertical={false} />
        <XAxis dataKey="label" tickLine={false} axisLine={false} tickMargin={8} interval="preserveStartEnd" />
        <YAxis
          tickLine={false}
          axisLine={false}
          tickMargin={8}
          width="auto"
          allowDecimals={false}
          tickFormatter={(value) => formatAdminDurationAxis(Number(value))}
        />
        <ChartTooltip
          content={
            <ChartTooltipContent formatter={(value) => formatAdminDuration(Number(value))} />
          }
        />
        <Area
          dataKey="runtime_seconds"
          type="monotone"
          fill="var(--color-runtime_seconds)"
          fillOpacity={0.2}
          stroke="var(--color-runtime_seconds)"
          strokeWidth={2}
        />
      </AreaChart>
    </ChartContainer>
  );
}

// --- Growth ----------------------------------------------------------------

const growthConfig = {
  issues: { label: "Issues", color: CHART.sky },
  chat_messages: { label: "Chat messages", color: CHART.violet },
  agents: { label: "Agents", color: CHART.emerald },
  workspaces: { label: "Workspaces", color: CHART.amber },
  signups: { label: "Signups", color: CHART.rose },
} satisfies ChartConfig;

export function UsageGrowthChart({
  data,
}: {
  data: Array<{
    label: string;
    issues: number;
    chat_messages: number;
    agents: number;
    workspaces: number;
    signups: number;
  }>;
}) {
  return (
    <ChartContainer config={growthConfig} className="aspect-[3/1] w-full">
      <LineChart data={data} margin={{ left: 0, right: 0, top: 4, bottom: 0 }}>
        <CartesianGrid vertical={false} />
        <XAxis dataKey="label" tickLine={false} axisLine={false} tickMargin={8} interval="preserveStartEnd" />
        <YAxis tickLine={false} axisLine={false} tickMargin={8} width="auto" allowDecimals={false} />
        <ChartTooltip content={<ChartTooltipContent />} />
        <ChartLegend content={<ChartLegendContent />} />
        {(["issues", "chat_messages", "agents", "workspaces", "signups"] as const).map((key) => (
          <Line
            key={key}
            dataKey={key}
            type="monotone"
            stroke={`var(--color-${key})`}
            strokeWidth={2}
            dot={false}
          />
        ))}
      </LineChart>
    </ChartContainer>
  );
}

// --- Clients ---------------------------------------------------------------
const clientsConfig = {
  web: { label: "Web", color: CHART.sky },
  desktop: { label: "Desktop", color: CHART.violet },
} satisfies ChartConfig;

export function UsageClientsChart({
  data,
}: {
  data: Array<{ label: string; web: number; desktop: number }>;
}) {
  return (
    <ChartContainer config={clientsConfig} className="aspect-[3/1] w-full">
      <BarChart data={data} margin={{ left: 0, right: 0, top: 4, bottom: 0 }}>
        <CartesianGrid vertical={false} />
        <XAxis dataKey="label" tickLine={false} axisLine={false} tickMargin={8} interval="preserveStartEnd" />
        <YAxis tickLine={false} axisLine={false} tickMargin={8} width="auto" allowDecimals={false} />
        <ChartTooltip content={<ChartTooltipContent />} />
        <ChartLegend content={<ChartLegendContent />} />
        <Bar dataKey="web" stackId="clients" fill="var(--color-web)" radius={[0, 0, 0, 0]} />
        <Bar dataKey="desktop" stackId="clients" fill="var(--color-desktop)" radius={[3, 3, 0, 0]} />
      </BarChart>
    </ChartContainer>
  );
}

// --- Throughput (issues opened + comments written) -------------------------

const throughputConfig = {
  issues_created: { label: "Issues", color: CHART.sky },
  comments: { label: "Comments", color: CHART.emerald },
} satisfies ChartConfig;

export function UsageThroughputChart({
  data,
}: {
  data: Array<{ label: string; issues_created: number; comments: number }>;
}) {
  return (
    <ChartContainer config={throughputConfig} className="aspect-[3/1] w-full">
      <BarChart data={data} margin={{ left: 0, right: 0, top: 4, bottom: 0 }}>
        <CartesianGrid vertical={false} />
        <XAxis dataKey="label" tickLine={false} axisLine={false} tickMargin={8} interval="preserveStartEnd" />
        <YAxis tickLine={false} axisLine={false} tickMargin={8} width="auto" allowDecimals={false} />
        <ChartTooltip content={<ChartTooltipContent />} />
        <ChartLegend content={<ChartLegendContent />} />
        <Bar dataKey="issues_created" fill="var(--color-issues_created)" radius={[3, 3, 0, 0]} />
        <Bar dataKey="comments" fill="var(--color-comments)" radius={[3, 3, 0, 0]} />
      </BarChart>
    </ChartContainer>
  );
}
