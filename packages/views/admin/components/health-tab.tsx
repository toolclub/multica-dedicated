"use client";

import { useQuery } from "@tanstack/react-query";
import { RefreshCw } from "@multica/ui/icons";
import { adminHealthOptions, type AdminHealth } from "@multica/core/admin";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import { Badge } from "@multica/ui/components/ui/badge";
import { useT } from "../../i18n";
import { AdminError, AdminLoading } from "./admin-states";
import { formatAdminDateTime } from "../format";

/**
 * Live instance health: build identity, schema readiness, and the in-process
 * realtime / daemon-WebSocket counters. This is the super-admin-gated view of
 * the same data /health + /health/realtime serve, so an operator does not need
 * shell access or REALTIME_METRICS_TOKEN to answer "is this instance healthy".
 */
export function HealthTab() {
  const { t } = useT("admin");
  const { data, isLoading, isError, isFetching, refetch } =
    useQuery(adminHealthOptions());

  if (isLoading) return <AdminLoading />;
  if (isError) return <AdminError message={t(($) => $.error)} />;

  const health: AdminHealth = data!;
  const ready = health.readiness.status === "ok";

  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between">
        <Badge variant={ready ? "secondary" : "destructive"}>
          {ready
            ? t(($) => $.health.ready)
            : t(($) => $.health.not_ready)}
        </Badge>
        <Button
          size="sm"
          variant="outline"
          onClick={() => refetch()}
          disabled={isFetching}
        >
          <RefreshCw className={isFetching ? "animate-spin motion-reduce:animate-none" : undefined} />
          {t(($) => $.health.refresh)}
        </Button>
      </div>

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard
          label={t(($) => $.health.server_version)}
          value={health.server_version || "—"}
        />
        <StatCard label={t(($) => $.health.pid)} value={String(health.pid)} />
        <StatCard
          label={t(($) => $.health.server_time)}
          value={formatAdminDateTime(health.server_time)}
        />
        <StatCard
          label={t(($) => $.health.migrations)}
          value={t(($) => $.health.migrations_value, {
            applied: health.readiness.applied_migrations,
            required: health.readiness.required_migrations,
          })}
        />
      </div>

      <div className="grid gap-4 lg:grid-cols-2">
        <MetricsCard
          title={t(($) => $.health.realtime)}
          empty={t(($) => $.health.no_metrics)}
          snapshot={health.realtime}
        />
        <MetricsCard
          title={t(($) => $.health.daemon_ws)}
          empty={t(($) => $.health.no_metrics)}
          snapshot={health.daemon_ws}
        />
      </div>
    </div>
  );
}

function StatCard({ label, value }: { label: string; value: string }) {
  return (
    <Card>
      <CardContent className="flex flex-col gap-1 py-4">
        <span className="text-caption text-muted-foreground">{label}</span>
        <span className="truncate text-title font-medium" title={value}>
          {value}
        </span>
      </CardContent>
    </Card>
  );
}

function MetricsCard({
  title,
  empty,
  snapshot,
}: {
  title: string;
  empty: string;
  snapshot: Record<string, unknown>;
}) {
  const entries = flattenSnapshot(snapshot);
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-body font-medium">{title}</CardTitle>
      </CardHeader>
      <CardContent>
        {entries.length === 0 ? (
          <p className="text-body text-muted-foreground">{empty}</p>
        ) : (
          <dl className="flex flex-col gap-1.5">
            {entries.map(([key, value]) => (
              <div
                key={key}
                className="flex items-baseline justify-between gap-4 text-body"
              >
                <dt className="min-w-0 truncate text-muted-foreground">{key}</dt>
                <dd className="shrink-0 font-mono tabular-nums">{value}</dd>
              </div>
            ))}
          </dl>
        )}
      </CardContent>
    </Card>
  );
}

/**
 * Flatten a metrics snapshot into displayable rows. Counters are namespaced
 * objects (e.g. `events.<type>.sent`), so a flat list is what makes the whole
 * snapshot scannable without a bespoke table per metric group. Arrays collapse
 * to their length — the console shows shape, not contents.
 */
function flattenSnapshot(
  obj: Record<string, unknown>,
  prefix = "",
): Array<[string, string]> {
  const rows: Array<[string, string]> = [];
  for (const [key, value] of Object.entries(obj)) {
    const path = prefix ? `${prefix}.${key}` : key;
    if (value !== null && typeof value === "object" && !Array.isArray(value)) {
      rows.push(...flattenSnapshot(value as Record<string, unknown>, path));
    } else if (Array.isArray(value)) {
      rows.push([path, String(value.length)]);
    } else {
      rows.push([path, String(value)]);
    }
  }
  return rows;
}
