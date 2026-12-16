import type { AdminAgent, AdminWorkspace } from "@multica/core/admin";

/**
 * Activity ranking for the console's statistics page.
 *
 * "How active is this workspace / agent" is not a single column: a workspace
 * that ran 40 tasks this week is busier than one with a big member roster but
 * no runs, and an agent that is queued behind ten others is not idle. So we
 * fold the base-table counts the console already reads into one comparable
 * score and rank by it, with recency and name as deterministic tie-breakers.
 *
 * The weights are deliberately opinionated and documented here so the ranking
 * is explainable to an operator: recent task completions dominate, live
 * capacity supports, static size barely matters.
 */

/** tasks(window)×5 + online runtimes×3 + agents + members. */
export function workspaceActivityScore(ws: AdminWorkspace): number {
  return (
    ws.tasks * 5 +
    ws.runtime_online_count * 3 +
    ws.agent_count +
    ws.member_count
  );
}

/** tasks(window)×5 + running×3 + queued. */
export function agentActivityScore(agent: AdminAgent): number {
  return agent.tasks * 5 + agent.running_count * 3 + agent.queued_count;
}

/** Epoch ms for a nullable ISO timestamp; 0 (never) sorts last. */
export function lastActiveMs(iso: string | null): number {
  if (!iso) return 0;
  const value = new Date(iso).getTime();
  return Number.isNaN(value) ? 0 : value;
}

function byScoreThenRecency<T>(
  list: T[],
  score: (item: T) => number,
  lastActive: (item: T) => string | null,
  name: (item: T) => string,
): T[] {
  return [...list].sort((a, b) => {
    const byScore = score(b) - score(a);
    if (byScore !== 0) return byScore;
    const byRecency = lastActiveMs(lastActive(b)) - lastActiveMs(lastActive(a));
    if (byRecency !== 0) return byRecency;
    return name(a).localeCompare(name(b));
  });
}

/** Activity-ranked copy of the workspace list (most active first). */
export function rankWorkspaces(list: AdminWorkspace[]): AdminWorkspace[] {
  return byScoreThenRecency(
    list,
    workspaceActivityScore,
    (ws) => ws.last_active_at,
    (ws) => ws.name || ws.slug,
  );
}

/** Activity-ranked copy of the agent list (most active first). */
export function rankAgents(list: AdminAgent[]): AdminAgent[] {
  return byScoreThenRecency(
    list,
    agentActivityScore,
    (agent) => agent.last_active_at,
    (agent) => agent.name,
  );
}

/** Score normalised to 0..1 against the busiest row, for the activity bar. */
export function activityFraction(score: number, max: number): number {
  if (!Number.isFinite(score) || score <= 0 || max <= 0) return 0;
  return Math.min(1, score / max);
}

/**
 * Group rows by a string key for the report distributions (providers, CLI
 * versions, statuses). Empty keys are dropped so a missing field does not
 * masquerade as a category; the result is sorted by count desc then key for a
 * stable render.
 */
export function distribution<T>(
  items: T[],
  key: (item: T) => string,
): Array<{ key: string; count: number }> {
  const counts = new Map<string, number>();
  for (const item of items) {
    const value = key(item);
    if (!value) continue;
    counts.set(value, (counts.get(value) ?? 0) + 1);
  }
  return [...counts.entries()]
    .map(([value, count]) => ({ key: value, count }))
    .sort((a, b) => b.count - a.count || a.key.localeCompare(b.key));
}
