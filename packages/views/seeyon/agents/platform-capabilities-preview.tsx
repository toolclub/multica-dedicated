"use client";

import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import {
  platformMCPVariables,
  type CapabilityPackage,
} from "@multica/core/seeyon/agents";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

export function PlatformCapabilitiesPreview({
  skills = [],
  mcpServers = {},
  onRemoveMCP,
}: {
  skills?: CapabilityPackage["agent"]["skills"];
  mcpServers?: CapabilityPackage["agent"]["mcp_servers"];
  onRemoveMCP?: (name: string) => void;
}) {
  const { t } = useT("agents");
  const paths = useWorkspacePaths();
  const servers = Object.entries(mcpServers);
  const variables = platformMCPVariables(mcpServers);
  if (!skills.length && !servers.length) return null;
  return (
    <section className="space-y-3 rounded-lg border border-border p-4">
      <h3 className="text-body font-medium">
        {t(($) => $.plaza.platform.title)}
      </h3>
      <p className="text-caption text-muted-foreground">
        {t(($) => $.plaza.platform.install_hint)}
      </p>
      {skills.length > 0 && (
        <ul className="flex flex-wrap gap-2" aria-label={t(($) => $.plaza.catalog.skills)}>
          {skills.map((skill) => (
            <li
              key={skill.directory}
              className="rounded-md bg-muted px-2 py-1 text-caption"
            >
              {skill.name}
            </li>
          ))}
        </ul>
      )}
      {servers.map(([name, config]) => (
        <details
          key={name}
          className="rounded-md border border-border px-3 py-2"
        >
          <summary className="cursor-pointer text-body">
            {t(($) => $.tabs.mcp_config)} · {name}
          </summary>
          <pre className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-all font-mono text-caption">
            {JSON.stringify(config, null, 2)}
          </pre>
          {onRemoveMCP && (
            <Button type="button" variant="ghost" size="sm" onClick={() => onRemoveMCP(name)}>
              {t(($) => $.plaza.remove)}
            </Button>
          )}
        </details>
      ))}
      {variables.length > 0 && (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.plaza.platform.variables_hint)}{" "}
          <code className="break-all">{variables.join(", ")}</code>{" "}
          <AppLink
            href={`${paths.settings()}?tab=variables`}
            className="underline"
          >
            {t(($) => $.plaza.platform.configure_variables)}
          </AppLink>
        </p>
      )}
    </section>
  );
}
