"use client";

import { AllPlatforms } from "@/features/landing/components/download/all-platforms";

import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { useLocale } from "@/features/landing/i18n";
import { SitePage } from "@/features/landing/site/site-page";
import { localizeHref } from "@/lib/landing-locale-path";
import { DownloadHero } from "@/features/landing/components/download/hero";
import { CliSection } from "@/features/landing/components/download/cli-section";
import { DownloadStarted } from "@/features/landing/components/download/started";
import { useDetectedPlatform } from "@/features/landing/components/download/use-detected-platform";
import { takePendingDownload } from "@/features/landing/utils/download-target";
import type { LatestRelease } from "@/features/landing/utils/github-release";
import type { DetectResult } from "@/features/landing/utils/os-detect";
import type { DownloadKey } from "@/features/landing/utils/parse-release-assets";

type DownloadProps =
  | { release: LatestRelease; managedBaseUrl: string }
  | { release: LatestRelease; platform: DetectResult; started: DownloadKey | null };

export function DownloadClient(props: DownloadProps) {
  if ("managedBaseUrl" in props) {
    return (
      <main className="mx-auto max-w-4xl space-y-6 px-4 py-12">
        <ManagedReleaseInfo version={props.release.version} baseUrl={props.managedBaseUrl} />
        <AllPlatforms assets={props.release.assets} managed />
      </main>
    );
  }
  return <PublicDownload {...props} />;
}

function PublicDownload({
  release,
  platform,
  started: startedFromUrl,
}: {
  release: LatestRelease;
  platform: DetectResult;
  /** Set when a homepage download button sent the visitor here. */
  started: DownloadKey | null;
}) {
  const router = useRouter();
  const { locale } = useLocale();
  const detected = useDetectedPlatform(platform);
  const [started, setStarted] = useState(startedFromUrl);
  const startedHref = started ? release.assets[started] : undefined;

  // The homepage click left a pending flag; start that file once. A reload
  // or a shared link shows the same page without downloading again.
  useEffect(() => {
    const href = startedFromUrl ? release.assets[startedFromUrl] : undefined;
    if (startedFromUrl && href && takePendingDownload(startedFromUrl)) window.location.assign(href);
  }, [startedFromUrl, release.assets]);

  return (
    <SitePage>
      {started && startedHref ? (
        <DownloadStarted
          downloadKey={started}
          href={startedHref}
          size={release.sizes[started]}
          onBack={() => {
            setStarted(null);
            if (startedFromUrl) router.replace(localizeHref(locale, "/download"), { scroll: false });
          }}
        />
      ) : (
        <>
          <DownloadHero detected={detected} release={release} onStart={setStarted} />
          <CliSection />
        </>
      )}
    </SitePage>
  );
}

function ManagedReleaseInfo({ version, baseUrl }: { version: string | null; baseUrl: string }) {
  const { t } = useLocale();
  const [serverAddress, setServerAddress] = useState("");
  useEffect(() => { setServerAddress(window.location.host); }, []);
  const d = t.download.managed;
  return (
    <section className="text-foreground">
      <div className="space-y-4">
        <h2 className="text-title font-semibold">{d.title}</h2>
        <p className="text-body">{d.instructions}</p>
        {serverAddress && <p className="text-body">{d.serverAddress} <code>{serverAddress}</code></p>}
        <p className="text-body">{d.linuxInstall}</p>
        <p className="text-body text-muted-foreground">{d.testBuild}</p>
        <div className="flex flex-wrap gap-6 text-body">
          <span>{version ?? t.download.hero.versionUnavailable}</span>
          <a href={`${baseUrl}/SHA256SUMS`} className="underline underline-offset-4">{d.checksums}</a>
          <a href={`${baseUrl}/manifest.json`} className="underline underline-offset-4">{d.manifest}</a>
        </div>
      </div>
    </section>
  );
}
