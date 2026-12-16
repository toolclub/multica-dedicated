"use client";

import { useEffect, useState, type ReactNode } from "react";
import { useConfigStore } from "@multica/core/config";
import { useDaemonSetupCommands } from "@multica/core/runtimes";
import { Terminal } from "@multica/ui/icons";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { CODE_LIGATURE_CLASS } from "@multica/ui/lib/code-style";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { CliInstallCommand, type CliInstallCommandLabels } from "../../common/cli-install-command";
import { DaemonSetupNotice } from "../../common/daemon-setup-notice";
import { useT } from "../../i18n";
import { cliInstallCommands, ldapSetupCommands } from "../cli-install-commands";

function CopyButton({ text, ariaLabel }: { text: string; ariaLabel: string }) {
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(t);
  }, [copied]);

  const handleCopy = () => {
    void copyText(text).then((ok) => {
      if (ok) setCopied(true);
    });
  };

  return (
    <TooltipHint label={ariaLabel}>
      <button
        type="button"
        onClick={handleCopy}
        aria-label={ariaLabel}
        className="shrink-0 rounded-xs p-1 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <CopyCheckIcon copied={copied} />
      </button>
    </TooltipHint>
  );
}

export function CommandRow({ cmd, copyAria }: { cmd: string; copyAria: string }) {
  return (
    <div className="flex items-start gap-2 rounded-lg bg-muted px-3 py-2.5 font-mono text-body">
      <Terminal
        className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground"
        aria-hidden
      />
      <code
        className={cn(
          "min-w-0 flex-1 break-all whitespace-pre-wrap tabular-nums",
          CODE_LIGATURE_CLASS,
        )}
      >
        {cmd}
      </code>
      <CopyButton text={cmd} ariaLabel={copyAria} />
    </div>
  );
}

export function CommandStep({
  n,
  label,
  children,
}: {
  n: number;
  label: string;
  children: ReactNode;
}) {
  return (
    <div>
      <p className="mb-1.5 text-caption font-medium text-foreground">
        {n}. {label}
      </p>
      {children}
    </div>
  );
}

type CliStepLabels = CliInstallCommandLabels & {
  install: string;
  setup: string;
  copy: string;
  hint?: string;
};

export function CliConnectionSteps({
  labels,
  children,
}: {
  labels: CliStepLabels;
  children?: (tokenCommand: string) => ReactNode;
}) {
  const { t } = useT("common");
  const authProvider = useConfigStore((s) => s.authProvider);
  const appUrl = useConfigStore((s) => s.daemonAppUrl);
  const serverUrl = useConfigStore((s) => s.daemonServerUrl);
  const configStatus = useConfigStore((s) => s.daemonConfigStatus);
  const commands = useDaemonSetupCommands();
  // seeyon: both entry points must install the lease-capable build from this server.
  const ldap = authProvider === "ldap";
  const install = cliInstallCommands(authProvider, appUrl);
  const setup = ldap ? ldapSetupCommands(serverUrl, appUrl) : null;
  if (ldap && configStatus !== "ready") {
    return <DaemonSetupNotice status={configStatus} />;
  }
  if (!install || (ldap && !setup)) {
    return <p role="status">{t(($) => $.cli_install_unavailable)}</p>;
  }
  const row = (cmd: string) => <CommandRow cmd={cmd} copyAria={labels.copy} />;
  const token = setup?.tokenCmd ?? (commands.status === "ready" ? commands.tokenCmd : null);
  return (
    <>
      <CommandStep n={1} label={labels.install}>
        {ldap ? row(install.unix) : <CliInstallCommand labels={labels}>{row}</CliInstallCommand>}
      </CommandStep>
      {install.windows && <CommandStep n={1} label={labels.windows}>{row(install.windows)}</CommandStep>}
      <div>
        <CommandStep n={2} label={labels.setup}>
          {setup ? row(setup.unix) : commands.status === "ready" ? (
            row(commands.setupCmd)
          ) : (
            <DaemonSetupNotice status={commands.status} />
          )}
        </CommandStep>
        {setup && <CommandStep n={2} label={labels.windows}>{row(setup.windows)}</CommandStep>}
        {token && labels.hint && (
          <p className="mt-1.5 text-micro leading-[1.55] text-muted-foreground">{labels.hint}</p>
        )}
      </div>
      {token && children?.(token)}
    </>
  );
}
