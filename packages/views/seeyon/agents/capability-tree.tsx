"use client";

import type {
  PlazaListing,
  PlazaInstallation,
} from "@multica/core/seeyon/agents";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { MaintenanceExplorer } from "./maintenance-explorer";

export function CapabilityTree({
  listing,
  installations,
  userId,
  wsId,
}: {
  listing: Pick<PlazaListing, "id" | "releaseId" | "version">;
  installations: PlazaInstallation[];
  userId: string;
  wsId: string;
}) {
  const { t } = useT("agents");
  const paths = useWorkspacePaths();
  const installedAgents = installations.filter(
    (item) => item.listingId === listing.id && item.workspaceId === wsId,
  );
  return (
    <div className="space-y-4">
      {installedAgents.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          {installedAgents.map((installation) => (
            <AppLink
              key={installation.agentId}
              href={`${paths.agentDetail(installation.agentId)}?view=inventory`}
              className="rounded-md border border-border px-3 py-2 text-caption hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {t(($) => $.plaza.catalog.open_agent)} · {installation.name}
            </AppLink>
          ))}
        </div>
      )}
      <MaintenanceExplorer
        key={`${listing.id}:${wsId}:${userId}`}
        listing={listing}
        userId={userId}
        wsId={wsId}
      />
    </div>
  );
}
