"use client";

// Workspace-level credential-sharing confirmation gate (US-2/US-3). Off is the
// compatibility default: installed CLI/desktop clients never send the
// confirmation header, so only a workspace that explicitly opts in gets the
// 409. Turning it on stops nothing that is already running, so unlike the
// foreign-agent policy there is no destructive preflight.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { KeyRound, Loader2 } from "@multica/ui/icons";
import {
  credentialSharingPolicyOptions,
  sharingApi,
  sharingKeys,
  type CredentialSharingMode,
} from "@multica/core/seeyon/sharing";
import { Switch } from "@multica/ui/components/ui/switch";
import { useT } from "../../i18n";

export function CredentialPolicySwitch({ wsId }: { wsId: string }) {
  const { t } = useT("agents");
  const queryClient = useQueryClient();
  const query = useQuery(credentialSharingPolicyOptions(wsId));

  const update = useMutation({
    mutationFn: (mode: CredentialSharingMode) =>
      sharingApi.updateCredentialPolicy(mode),
    onSuccess: (mode) => {
      toast.success(
        mode === "required"
          ? t(
              ($) =>
                $.sharing_governance.credential_confirmation.updated_required,
            )
          : t(($) => $.sharing_governance.credential_confirmation.updated_off),
      );
      // Echo the persisted value before the refetch so the switch cannot
      // flicker back to its pre-mutation state.
      queryClient.setQueryData(
        credentialSharingPolicyOptions(wsId).queryKey,
        mode,
      );
      // This switch and anything else reading the mode share this prefix.
      void queryClient.invalidateQueries({ queryKey: sharingKeys.all(wsId) });
    },
    onError: (error: Error) =>
      toast.error(
        error.message ||
          t(
            ($) =>
              $.sharing_governance.credential_confirmation.update_failed,
          ),
      ),
  });

  const mode = query.data ?? "off";
  const required = mode === "required";
  const pending = query.isPending || update.isPending;

  return (
    <section className="rounded-lg border">
      <div className="flex items-start gap-3 p-4">
        <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground">
          {pending ? (
            <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
          ) : (
            <KeyRound className="h-4 w-4" aria-hidden="true" />
          )}
        </span>
        <div className="min-w-0 flex-1 space-y-1">
          <h3 className="text-body font-medium">
            {t(($) => $.sharing_governance.credential_confirmation.title)}
          </h3>
          <p className="text-caption leading-relaxed text-muted-foreground">
            {required
              ? t(
                  ($) =>
                    $.sharing_governance.credential_confirmation.required_note,
                )
              : t(($) => $.sharing_governance.credential_confirmation.off_note)}
          </p>
          {/* Why the default is off: old clients cannot answer the 409, so an
              admin must see this before choosing to require confirmation. */}
          <p
            data-testid="credential-confirmation-legacy-note"
            className="text-caption leading-relaxed text-muted-foreground"
          >
            {t(
              ($) =>
                $.sharing_governance.credential_confirmation
                  .legacy_clients_note,
            )}
          </p>
        </div>
        <Switch
          data-testid="credential-sharing-policy-switch"
          aria-label={t(
            ($) => $.sharing_governance.credential_confirmation.title,
          )}
          checked={required}
          disabled={pending}
          aria-busy={pending || undefined}
          onCheckedChange={(checked) =>
            update.mutate(checked ? "required" : "off")
          }
        />
      </div>
    </section>
  );
}
