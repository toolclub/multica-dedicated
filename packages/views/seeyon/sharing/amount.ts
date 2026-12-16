// Money helpers for the publisher-side sharing summary (sub-requirement ③).
// Fork-only: the community runtimes utils keep their own private tick constant
// for `estimateCost`, which needs a per-model rate table; this conversion is
// for aggregates that have no model dimension and therefore only carry the
// provider's authoritative figure.

// Providers report cost in ticks of 1e-10 USD (xAI's unit), which keeps
// sub-cent turn costs exact as integers all the way from the agent to here.
const COST_USD_TICKS_PER_USD = 10_000_000_000;

/**
 * Provider-reported cost (1e-10 USD ticks) as USD.
 *
 * Used where the amount cannot be estimated from a price table — the
 * publisher's per-workspace summary aggregates token counts that have no model
 * dimension, so the authoritative figure is the only amount there is.
 */
export function costTicksToUsd(ticks: number): number {
  return ticks / COST_USD_TICKS_PER_USD;
}
