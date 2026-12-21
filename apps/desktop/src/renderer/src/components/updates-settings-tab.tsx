import { useCallback, useEffect, useState } from "react";
import { AlertCircle, ArrowDownToLine, Check, ExternalLink, Loader2 } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Switch } from "@multica/ui/components/ui/switch";
import { useT } from "@multica/views/i18n";
import { SettingsCard, SettingsRow, SettingsTab } from "@multica/views/settings";
import { toast } from "sonner";
import { deploymentDownloadPageUrl } from "../platform/download-page";

type CheckState =
  | { status: "idle" }
  | { status: "checking" }
  | { status: "up-to-date" }
  | { status: "available"; latestVersion: string }
  | { status: "downloading"; latestVersion: string; percent: number | null }
  | { status: "ready"; latestVersion: string }
  | { status: "error"; message: string };

// Managed builds update from THIS deployment's own feed: Windows/Linux through
// electron-updater against the baked feed, macOS through the in-place payload
// updater. Both register the `updater:*` IPC, so the same tab (current version,
// automatic updates, and a manual "Check now") is offered here too — the old
// managed branch hid it and left users with no way to check.
export function UpdatesSettingsTab() {
  return <AutomaticUpdatesSettingsTab />;
}

function AutomaticUpdatesSettingsTab() {
  const { t } = useT("settings");
  const [state, setState] = useState<CheckState>({ status: "idle" });
  const [automaticUpdates, setAutomaticUpdates] = useState(true);
  const [preferencesReady, setPreferencesReady] = useState(false);
  const [savingPreference, setSavingPreference] = useState(false);
  const currentVersion = window.desktopAPI.appInfo.version;
  const downloadPageUrl = deploymentDownloadPageUrl(window.desktopAPI.runtimeConfig);

  useEffect(() => {
    let mounted = true;
    void window.updater
      .getPreferences()
      .then((preferences) => {
        if (mounted) setAutomaticUpdates(preferences.automaticUpdates);
      })
      .catch(() => {
        // The main process falls back to enabled when preferences cannot be
        // read. Keep the same safe default if IPC itself becomes unavailable.
      })
      .finally(() => {
        if (mounted) setPreferencesReady(true);
      });

    return () => {
      mounted = false;
    };
  }, []);

  const handleAutomaticUpdatesChange = useCallback(
    async (enabled: boolean) => {
      setSavingPreference(true);
      try {
        const preferences = await window.updater.setAutomaticUpdates(enabled);
        setAutomaticUpdates(preferences.automaticUpdates);
        toast.success(t(($) => $.auto_save.toast_saved), {
          id: "settings-auto-save",
        });
      } catch {
        toast.error(t(($) => $.desktop.updates.automatic_updates_save_failed));
      } finally {
        setSavingPreference(false);
      }
    },
    [t],
  );

  const handleCheck = useCallback(async () => {
    setState({ status: "checking" });
    const result = await window.updater.checkForUpdates();
    if (!result.ok) {
      setState({ status: "error", message: result.error });
      return;
    }
    if (result.downloadState?.status === "downloaded") {
      setState({ status: "ready", latestVersion: result.downloadState.version });
      return;
    }
    if (result.downloadState?.status === "downloading") {
      setState({ status: "downloading", latestVersion: result.downloadState.version, percent: null });
      return;
    }
    setState(
      result.available
        ? { status: "available", latestVersion: result.latestVersion }
        : { status: "up-to-date" },
    );
  }, []);

  // The user downloads explicitly; track the transfer and the ready state.
  useEffect(() => {
    let mounted = true;
    void window.updater.getDownloadState?.().then((snapshot) => {
      if (!mounted || snapshot.status !== "downloaded") return;
      setState((prev) => prev.status === "idle"
        ? { status: "ready", latestVersion: snapshot.version }
        : prev);
    }).catch(() => {
      // A manual check and the live download events remain available.
    });
    const offProgress = window.updater.onDownloadProgress((progress) => {
      setState((prev) =>
        prev.status === "available" || prev.status === "downloading"
          ? { status: "downloading", latestVersion: prev.latestVersion, percent: Math.round(progress.percent) }
          : prev,
      );
    });
    const offDownloaded = window.updater.onUpdateDownloaded((info) => {
      setState({ status: "ready", latestVersion: info.version });
    });
    return () => {
      mounted = false;
      offProgress();
      offDownloaded();
    };
  }, []);

  const startDownload = useCallback(async () => {
    setState((prev) =>
      prev.status === "available"
        ? { status: "downloading", latestVersion: prev.latestVersion, percent: null }
        : prev,
    );
    const result = (await window.updater.downloadUpdate()) as unknown;
    if (result && typeof result === "object" && "ok" in result && !(result as { ok?: boolean }).ok) {
      setState((prev) =>
        prev.status === "downloading"
          ? { status: "available", latestVersion: prev.latestVersion }
          : prev,
      );
      toast.error(
        t(($) => $.desktop.updates.notif_error, {
          error: String((result as { error?: unknown }).error ?? ""),
        }),
      );
    }
  }, [t]);

  // Linux: the package manager install can fail or be declined (polkit);
  // surface the failure instead of silently doing nothing.
  const installNow = useCallback(async () => {
    const result = await window.updater.installUpdate();
    if (result && typeof result === "object" && !result.ok) {
      toast.error(
        t(($) => $.desktop.updates.notif_error, {
          error: result.error ?? "",
        }),
      );
    }
  }, [t]);

  return (
    <SettingsTab
      title={t(($) => $.desktop.updates.title)}
    >
      <SettingsCard>
        <SettingsRow label={t(($) => $.desktop.updates.current_version)}>
          <span className="font-mono text-caption text-muted-foreground">
            v{currentVersion}
          </span>
        </SettingsRow>

        <SettingsRow
          label={t(($) => $.desktop.updates.automatic_updates_title)}
          description={t(($) => $.desktop.updates.automatic_updates_description)}
        >
          <Switch
            checked={automaticUpdates}
            onCheckedChange={handleAutomaticUpdatesChange}
            disabled={!preferencesReady || savingPreference}
            aria-label={t(($) => $.desktop.updates.automatic_updates_title)}
          />
        </SettingsRow>

        <SettingsRow
          label={t(($) => $.desktop.updates.check_section_title)}
          align="start"
          description={
            <>
              <p>{t(($) => $.desktop.updates.check_section_description)}</p>
              {state.status === "up-to-date" && (
                <p className="mt-2 inline-flex items-center gap-1.5">
                  <Check className="size-3.5 text-success" />
                  {t(($) => $.desktop.updates.up_to_date)}
                </p>
              )}
              {state.status === "available" && (
                <p className="mt-2 inline-flex items-center gap-1.5">
                  <ArrowDownToLine className="size-3.5 text-primary" />
                  {t(($) => $.desktop.updates.check_available, {
                    version: state.latestVersion,
                  })}
                </p>
              )}
              {state.status === "downloading" && (
                <p className="mt-2 inline-flex items-center gap-1.5">
                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none text-primary" />
                  {t(($) => $.desktop.updates.notif_downloading, {
                    version: state.latestVersion,
                    percent: state.percent ?? 0,
                  })}
                </p>
              )}
              {state.status === "ready" && (
                <p className="mt-2 inline-flex items-center gap-1.5">
                  <Check className="size-3.5 text-success" />
                  {t(($) => $.desktop.updates.notif_ready, {
                    version: state.latestVersion,
                  })}
                </p>
              )}
              {state.status === "error" && (
                <p className="mt-2 inline-flex items-center gap-1.5 text-destructive">
                  <AlertCircle className="size-3.5" />
                  {state.message}
                </p>
              )}
            </>
          }
        >
          <div className="flex items-center gap-2">
            {state.status === "available" || state.status === "downloading" ? (
              <Button
                size="sm"
                onClick={() => void startDownload()}
                disabled={state.status === "downloading"}
              >
                {state.status === "downloading" ? (
                  <>
                    <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                    {t(($) => $.desktop.updates.checking)}
                  </>
                ) : (
                  t(($) => $.desktop.updates.download_now)
                )}
              </Button>
            ) : null}
            {state.status === "ready" ? (
              <Button size="sm" onClick={() => void installNow()}>
                {t(($) => $.desktop.updates.notif_restart)}
              </Button>
            ) : null}
            {downloadPageUrl ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => window.desktopAPI.openExternal(downloadPageUrl)}
              >
                <ExternalLink className="size-3.5" />
                {t(($) => $.desktop.updates.open_download_page)}
              </Button>
            ) : null}
            <Button
              variant="outline"
              size="sm"
              onClick={handleCheck}
              disabled={
                state.status === "checking" ||
                state.status === "downloading" ||
                state.status === "ready"
              }
            >
              {state.status === "checking" ? (
                <>
                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                  {t(($) => $.desktop.updates.checking)}
                </>
              ) : (
                t(($) => $.desktop.updates.check_now)
              )}
            </Button>
          </div>
        </SettingsRow>
      </SettingsCard>
    </SettingsTab>
  );
}
