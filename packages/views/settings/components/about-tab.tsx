"use client";

import { useEffect, useState } from "react";
import { Download, ExternalLink } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { useConfigStore } from "@multica/core/config";
import { useT } from "../../i18n";
import { SettingsCard, SettingsRow, SettingsTab } from "./settings-layout";

// Build-time provenance written into apps/web/public/build-info.json by the
// web image build (Dockerfile.web). Fetched from the same origin at runtime;
// absent on non-managed deployments, where only the server version shows.
interface BuildInfo {
  release_version?: string;
  source_commit?: string;
  built_at?: string;
}

export function AboutTab() {
  const { t } = useT("settings");
  const serverVersion = useConfigStore((state) => state.serverVersion);
  const [buildInfo, setBuildInfo] = useState<BuildInfo | null>(null);

  useEffect(() => {
    let mounted = true;
    fetch("/build-info.json")
      .then((response) => (response.ok ? response.json() : null))
      .then((info: BuildInfo | null) => {
        if (mounted) setBuildInfo(info);
      })
      .catch(() => {
        // Unmanaged deployments do not ship the file; the server version row
        // below still carries the essential version signal.
      });
    return () => {
      mounted = false;
    };
  }, []);

  // Same-origin /download: works on web and follows the desktop's configured
  // server through the deployment's single entry point.
  const downloadUrl = "/download";

  const formatTime = (iso: string) => {
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return iso;
    return date.toISOString().replace("T", " ").replace("Z", " UTC");
  };

  return (
    <SettingsTab title={t(($) => $.about.title)}>
      <SettingsCard>
        <SettingsRow label={t(($) => $.about.edition)}>
          <span className="text-caption text-muted-foreground">
            {t(($) => $.about.edition_value)}
          </span>
        </SettingsRow>
        <SettingsRow label={t(($) => $.about.server_version)}>
          <span className="font-mono text-caption text-muted-foreground">
            {serverVersion || "—"}
          </span>
        </SettingsRow>
        {buildInfo?.release_version ? (
          <SettingsRow label={t(($) => $.about.release_version)}>
            <span className="font-mono text-caption text-muted-foreground">
              {buildInfo.release_version}
            </span>
          </SettingsRow>
        ) : null}
        {buildInfo?.source_commit ? (
          <SettingsRow label={t(($) => $.about.source_commit)}>
            <span className="font-mono text-caption text-muted-foreground">
              {buildInfo.source_commit.slice(0, 12)}
            </span>
          </SettingsRow>
        ) : null}
        {buildInfo?.built_at ? (
          <SettingsRow label={t(($) => $.about.built_at)}>
            <span className="font-mono text-caption text-muted-foreground">
              {formatTime(buildInfo.built_at)}
            </span>
          </SettingsRow>
        ) : null}
      </SettingsCard>
      <SettingsCard>
        <SettingsRow
          label={t(($) => $.about.download_title)}
          description={t(($) => $.about.download_description)}
        >
          <Button variant="outline" size="sm" onClick={() => window.open(downloadUrl, "_blank", "noopener")}>
            <Download className="size-3.5" />
            {t(($) => $.about.download_action)}
            <ExternalLink className="size-3 text-muted-foreground" />
          </Button>
        </SettingsRow>
      </SettingsCard>
    </SettingsTab>
  );
}
