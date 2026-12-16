/**
 * Format an RFC3339 timestamp for the console tables. Absolute, locale-aware
 * date + time is the right register here: an operator comparing "when was this
 * workspace created / when did this runtime last check in" needs a concrete
 * instant, not a relative "3 days ago". Empty input renders an em dash so a
 * missing timestamp reads as "not set" instead of "Invalid Date".
 */
export function formatAdminDateTime(iso: string | null | undefined): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "—";
  return date.toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

/** Short month/day label for chart axes, from a `YYYY-MM-DD` UTC day. */
export function formatAdminDayLabel(day: string): string {
  if (!day) return "";
  const date = new Date(`${day}T00:00:00Z`);
  if (Number.isNaN(date.getTime())) return day;
  return date.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  });
}

/**
 * `cost_usd_ticks` is 1e-10 USD (the provider's own price). Precision scales
 * with magnitude so a screen showing sub-cent spend and five-figure spend at
 * the same time does not round either to a useless value.
 */
export function formatAdminUsdFromTicks(ticks: number): string {
  const usd = (ticks || 0) / 1e10;
  if (usd === 0) return "$0.00";
  const abs = Math.abs(usd);
  if (abs < 0.01) return `$${usd.toFixed(4)}`;
  if (abs < 1) return `$${usd.toFixed(3)}`;
  if (abs < 1000) return `$${usd.toFixed(2)}`;
  return `$${Math.round(usd).toLocaleString()}`;
}

/** Compact integer for KPI tiles: 12.3K, 1.2M. */
export function formatAdminCompact(value: number): string {
  if (!value) return "0";
  return new Intl.NumberFormat(undefined, {
    notation: "compact",
    maximumFractionDigits: 1,
  }).format(value);
}

/** Human duration from seconds, e.g. "2d 3h", "45m". */
export function formatAdminDuration(seconds: number): string {
  if (!seconds || seconds <= 0) return "0m";
  const total = Math.floor(seconds);
  const days = Math.floor(total / 86400);
  const hours = Math.floor((total % 86400) / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  if (days > 0) return `${days}d ${hours}h`;
  if (hours > 0) return `${hours}h ${minutes}m`;
  return `${minutes}m`;
}

/** Fraction (0..1) as a percentage string with one decimal. */
export function formatAdminPercent(fraction: number): string {
  if (!Number.isFinite(fraction) || fraction <= 0) return "0%";
  return `${(fraction * 100).toFixed(1)}%`;
}

/**
 * Short duration for chart axes, where space is tight: minutes under an hour,
 * then hours, then whole days. Detail (the "1d 3h" form) stays in cells and
 * tooltips via formatAdminDuration.
 */
export function formatAdminDurationAxis(seconds: number): string {
  if (!seconds || seconds <= 0) return "0";
  if (seconds < 3600) return `${Math.round(seconds / 60)}m`;
  if (seconds < 86400) return `${Math.round(seconds / 3600)}h`;
  return `${Math.round(seconds / 86400)}d`;
}
