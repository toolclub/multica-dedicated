"use client";

import { Card, CardContent } from "@multica/ui/components/ui/card";
import { CliConnectionSteps } from "../../runtimes/components/cli-connection-steps";
import { useT } from "../../i18n";

export function CliInstallInstructions() {
  const { t } = useT("onboarding");
  return (
    <Card className="w-full">
      <CardContent className="space-y-4 pt-4">
        <p className="text-caption leading-[1.55] text-muted-foreground">
          {t(($) => $.cli_install.intro)}
        </p>
        <CliConnectionSteps
          labels={{
            install: t(($) => $.cli_install.step1_label),
            setup: t(($) => $.cli_install.step2_label),
            group: t(($) => $.cli_install.platform_group),
            macosLinux: t(($) => $.cli_install.platform_macos_linux),
            windows: t(($) => $.cli_install.platform_windows),
            copy: t(($) => $.cli_install.copy_aria),
          }}
        />
      </CardContent>
    </Card>
  );
}
