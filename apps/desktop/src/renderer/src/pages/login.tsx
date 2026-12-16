import { LDAPLoginPage } from "@multica/views/auth";
import { DragStrip } from "@multica/views/platform";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { useT } from "@multica/views/i18n";
import { ServerSettingsButton } from "../components/server-settings";

// This managed distribution always signs in with an account and password,
// including offline/first-run states. It never offers cloud email sign-in.
export function DesktopLoginPage({ disabled = false }: { disabled?: boolean }) {
  const { t } = useT("settings");
  return (
    <div className="flex h-screen flex-col overflow-y-auto">
      <DragStrip />
      <LDAPLoginPage
        logo={<MulticaIcon mode="intro" size={48} />}
        className="flex flex-1 items-center justify-center px-4 py-8"
        disabled={disabled}
        requireLDAPServer
        onSuccess={() => {
          // The auth store and workspace query drive desktop bootstrapping.
        }}
        extra={<div className="space-y-2 text-center">
          {disabled && <p className="text-body text-muted-foreground">{t(($) => $.desktop.server.setup_required)}</p>}
          <ServerSettingsButton />
        </div>}
      />
    </div>
  );
}
