"use client";

// Global consent dialog for cross-workspace credential sharing (spec CB-4).
//
// Mounted once by the dashboard shell. It renders nothing until the headless
// API layer (packages/core/seeyon/sharing/credential-confirmation.ts) parks a
// refusal here, then explains where the initiator's variable values are going
// and resolves that request: confirm → the API layer retries with the
// confirmation header; cancel/dismiss → the original 409 propagates. Names
// only — the server never sends values, so there is nothing secret to render.
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import {
  settleCredentialConfirmation,
  usePendingCredentialConfirmation,
} from "@multica/core/seeyon/sharing";
import { useT } from "../../i18n";

export function CredentialConfirmationDialog() {
  const { t } = useT("agents");
  const pending = usePendingCredentialConfirmation();

  if (!pending) return null;

  return (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open) settleCredentialConfirmation(false);
      }}
    >
      <AlertDialogContent data-testid="credential-confirmation-dialog">
        <AlertDialogHeader>
          <AlertDialogTitle>
            {t(($) => $.credential_confirmation.title)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $.credential_confirmation.body)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {pending.names.length > 0 && (
          <div className="grid gap-2">
            <p className="text-caption font-medium text-foreground">
              {t(($) => $.credential_confirmation.names_label)}
            </p>
            <ul
              data-testid="credential-confirmation-names"
              className="grid gap-1 text-caption text-muted-foreground"
            >
              {pending.names.map((name) => (
                <li key={name} className="font-mono">
                  {name}
                </li>
              ))}
            </ul>
          </div>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel
            data-testid="credential-confirmation-cancel"
            onClick={() => settleCredentialConfirmation(false)}
          >
            {t(($) => $.credential_confirmation.cancel)}
          </AlertDialogCancel>
          <AlertDialogAction
            data-testid="credential-confirmation-confirm"
            onClick={() => settleCredentialConfirmation(true)}
          >
            {t(($) => $.credential_confirmation.confirm)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
