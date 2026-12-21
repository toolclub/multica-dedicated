"use client";

import { useEffect, useRef, useState } from "react";
import { ArrowDownToLine, ExternalLink, Loader2, RefreshCw, X } from "@multica/ui/icons";
import { useT } from "@multica/views/i18n";
import { deploymentDownloadPageUrl } from "../platform/download-page";

// A check only reports availability; the user downloads explicitly, sees the
// transfer, then restarts into the new build. Nothing is pulled silently.
type UpdateState =
  | { status: "idle" }
  | { status: "available"; version: string }
  | { status: "downloading"; version: string; percent: number | null }
  | { status: "ready"; version: string };

export function ManagedUpdateNotification() {
  const { t } = useT("settings");
  const [state, setState] = useState<UpdateState>({ status: "idle" });
  const [dismissed, setDismissed] = useState(false);
  // Dismissal applies to the version the user said "not now" to, so the hourly
  // check cannot pop the same prompt again while they are busy. A new version
  // (or a manual install from Settings) is what brings it back.
  const dismissedVersionRef = useRef<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const downloadPageUrl = deploymentDownloadPageUrl(window.desktopAPI.runtimeConfig);

  useEffect(() => {
    const offAvailable = window.updater.onUpdateAvailable((info) => {
      setState({ status: "available", version: info.version });
      setError(null);
      if (dismissedVersionRef.current !== info.version) {
        setDismissed(false);
      }
    });
    const offProgress = window.updater.onDownloadProgress((progress) => {
      setState((prev) =>
        prev.status === "available" || prev.status === "downloading"
          ? {
              status: "downloading",
              version: prev.version,
              percent: Math.round(progress.percent),
            }
          : prev,
      );
    });
    const offDownloaded = window.updater.onUpdateDownloaded((info) => {
      setState({ status: "ready", version: info.version });
      // A completed download is a new, actionable state: show the restart
      // prompt even if the earlier "available" prompt was dismissed (an
      // auto-download can still be running after "not now").
      setDismissed(false);
    });
    return () => {
      offAvailable();
      offProgress();
      offDownloaded();
    };
  }, []);

  const dismiss = () => {
    if (state.status !== "idle") {
      dismissedVersionRef.current = state.version;
    }
    setDismissed(true);
  };

  // Esc closes the prompt like any other dialog; the overlay itself is
  // pointer-transparent so clicks on the app behind it are never swallowed.
  useEffect(() => {
    if (state.status === "idle" || dismissed) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        dismissedVersionRef.current = state.version;
        setDismissed(true);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [dismissed, state]);

  const startDownload = async () => {
    setError(null);
    setState((prev) =>
      prev.status === "available"
        ? { status: "downloading", version: prev.version, percent: null }
        : prev,
    );
    const result = (await window.updater.downloadUpdate()) as unknown;
    if (result && typeof result === "object" && "ok" in result && !(result as { ok?: boolean }).ok) {
      setState((prev) =>
        prev.status === "downloading"
          ? { status: "available", version: prev.version }
          : prev,
      );
      setError(String((result as { error?: unknown }).error ?? ""));
    }
  };

  if (state.status === "idle" || dismissed) return null;

  // Install (Linux runs the package manager through a polkit dialog) can
  // fail or be declined; surface it instead of silently doing nothing.
  const installNow = async () => {
    const result = await window.updater.installUpdate();
    if (result && typeof result === "object" && !result.ok) {
      setError(result.error ?? "");
    }
  };

  const title =
    state.status === "available"
      ? t(($) => $.desktop.updates.notif_title_available)
      : state.status === "downloading"
        ? t(($) => $.desktop.updates.notif_title_downloading)
        : t(($) => $.desktop.updates.notif_title_ready);

  // Centered on purpose: a bottom-right toast is easy to miss behind other
  // windows, and an update prompt is a whole-app message. The overlay is
  // pointer-transparent except for the card itself, so work behind it stays
  // fully interactive until the user acknowledges the prompt.
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4 [pointer-events:none]">
      <div className="pointer-events-auto relative w-96 rounded-lg border border-border bg-background p-4 shadow-menu animate-in fade-in zoom-in-95 duration-300">
        <button
          type="button"
          aria-label={t(($) => $.desktop.updates.notif_dismiss)}
          onClick={dismiss}
          className="absolute top-2 right-2 rounded-md p-1.5 text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
        >
          <X className="size-3.5" />
        </button>

        <div className="flex items-start gap-3">
          <div className="mt-0.5 rounded-md bg-success/10 p-1.5">
            {state.status === "downloading" ? (
              <Loader2 className="size-4 animate-spin motion-reduce:animate-none text-success" />
            ) : state.status === "ready" ? (
              <RefreshCw className="size-4 text-success" />
            ) : (
              <ArrowDownToLine className="size-4 text-success" />
            )}
          </div>
          <div className="flex-1 min-w-0">
            <p className="text-body font-medium">{title}</p>
            <p className="text-caption text-muted-foreground mt-0.5">
              {state.status === "available"
                ? t(($) => $.desktop.updates.notif_available, { version: state.version })
                : state.status === "downloading"
                  ? t(($) => $.desktop.updates.notif_downloading, {
                      version: state.version,
                      percent: state.percent ?? 0,
                    })
                  : t(($) => $.desktop.updates.notif_ready, { version: state.version })}
            </p>
            {error ? (
              <div className="text-caption text-destructive mt-1">
                <p>{t(($) => $.desktop.updates.notif_error, { error })}</p>
                {downloadPageUrl ? (
                  <p className="mt-0.5">
                    {t(($) => $.desktop.updates.notif_manual_hint)}{" "}
                    <button
                      type="button"
                      onClick={() => window.desktopAPI.openExternal(downloadPageUrl)}
                      className="underline underline-offset-2 hover:text-foreground"
                    >
                      {t(($) => $.desktop.updates.open_download_page)}
                    </button>
                  </p>
                ) : null}
              </div>
            ) : null}
            <div className="mt-2 flex items-center gap-1.5">
              {state.status === "available" ? (
                <button
                  type="button"
                  onClick={() => void startDownload()}
                  className="inline-flex items-center rounded-md bg-primary px-3 py-1.5 text-caption font-medium text-primary-foreground hover:bg-primary/90 transition-colors"
                >
                  {t(($) => $.desktop.updates.notif_download)}
                </button>
              ) : null}
              {state.status === "ready" ? (
                <button
                  type="button"
                  onClick={() => void installNow()}
                  className="inline-flex items-center rounded-md bg-primary px-3 py-1.5 text-caption font-medium text-primary-foreground hover:bg-primary/90 transition-colors"
                >
                  {t(($) => $.desktop.updates.notif_restart)}
                </button>
              ) : null}
              {downloadPageUrl ? (
                <button
                  type="button"
                  onClick={() => window.desktopAPI.openExternal(downloadPageUrl)}
                  className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-3 py-1.5 text-caption font-medium text-foreground hover:bg-accent transition-colors"
                >
                  <ExternalLink className="size-3" />
                  {t(($) => $.desktop.updates.open_download_page)}
                </button>
              ) : null}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
