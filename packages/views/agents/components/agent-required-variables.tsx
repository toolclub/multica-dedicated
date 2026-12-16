"use client";

// Read-only list of the variable names an agent references (spec S-16). Names
// only, never values; each name links to the personal "My variables" tab so a
// viewer can configure their own value before running the agent.
import { KeyRound } from "@multica/ui/icons";
import type { Agent } from "@multica/core/types";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

export function AgentRequiredVariables({ agent }: { agent: Agent }) {
  const { t } = useT("agents");
  const paths = useWorkspacePaths();
  const names = agent.required_variables ?? [];
  if (names.length === 0) return null;

  const href = `${paths.settings()}?tab=variables`;

  return (
    <section className="rounded-lg border">
      <div className="flex items-start gap-3 p-4">
        <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground">
          <KeyRound className="h-4 w-4" />
        </span>
        <div className="min-w-0 flex-1 space-y-1">
          <h3 className="text-body font-medium">
            {t(($) => $.required_variables.title)}
          </h3>
          <p className="text-caption leading-relaxed text-muted-foreground">
            {t(($) => $.required_variables.hint)}
          </p>
        </div>
      </div>
      <div className="flex flex-wrap gap-1.5 border-t px-4 py-3">
        {names.map((name) => (
          <AppLink
            key={name}
            href={href}
            aria-label={t(($) => $.required_variables.open_action, { name })}
            className="rounded-md border border-surface-border bg-surface-hover px-2 py-1 font-mono text-caption text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {name}
          </AppLink>
        ))}
      </div>
    </section>
  );
}
