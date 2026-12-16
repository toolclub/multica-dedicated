"use client";

// Workspace-level hard stop for foreign agents (spec FR3, contract 4/5).
// Turning the switch off is destructive — it stops every active share in this
// workspace — so the server answers the first `deny` with the preflight list
// and writes nothing; only the confirmed re-send applies it.
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Loader2, Shield as ShieldAlert } from "@multica/ui/icons";
import {
  foreignAgentPolicyOptions,
  sharingApi,
  sharingKeys,
  type ForeignAgentPolicy,
  type PolicyUpdateResult,
} from "@multica/core/seeyon/sharing";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { Switch } from "@multica/ui/components/ui/switch";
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
import { useT } from "../../i18n";

export function PolicySwitch({ wsId }: { wsId: string }) {
  const { t } = useT("agents");
  const queryClient = useQueryClient();
  const query = useQuery(foreignAgentPolicyOptions(wsId));
  // Set when the server answered a `deny` with the preflight list. Holds the
  // list until the admin confirms or dismisses it.
  const [preflight, setPreflight] = useState<PolicyUpdateResult | null>(null);

  const update = useMutation({
    mutationFn: ({
      policy,
      confirm,
    }: {
      policy: ForeignAgentPolicy;
      confirm: boolean;
    }) => sharingApi.updatePolicy(policy, confirm),
    onSuccess: (result) => {
      if (!result.applied) {
        setPreflight(result);
        return;
      }
      setPreflight(null);
      toast.success(
        result.policy === "deny"
          ? t(($) => $.sharing_governance.policy.updated_deny)
          : t(($) => $.sharing_governance.policy.updated_allow),
      );
      void queryClient.invalidateQueries({ queryKey: sharingKeys.all(wsId) });
      // Members' callability changed with the policy, so their lists are stale.
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.agents(wsId),
      });
    },
    onError: (error: Error) =>
      toast.error(error.message || t(($) => $.sharing_governance.policy.update_failed)),
  });

  const policy: ForeignAgentPolicy = query.data ?? "allow";
  const deny = policy === "deny";
  const pending = query.isPending || update.isPending;

  return (
    <section className="rounded-lg border">
      <div className="flex items-start gap-3 p-4">
        <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground">
          {pending ? (
            <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
          ) : (
            <ShieldAlert className="h-4 w-4" aria-hidden="true" />
          )}
        </span>
        <div className="min-w-0 flex-1 space-y-1">
          <h3 className="text-body font-medium">
            {t(($) => $.sharing_governance.policy.title)}
          </h3>
          <p className="text-caption leading-relaxed text-muted-foreground">
            {deny
              ? t(($) => $.sharing_governance.policy.deny_note)
              : t(($) => $.sharing_governance.policy.allow_note)}
          </p>
        </div>
        <Switch
          data-testid="foreign-agent-policy-switch"
          aria-label={t(($) => $.sharing_governance.policy.title)}
          checked={!deny}
          disabled={pending}
          aria-busy={pending || undefined}
          onCheckedChange={(checked) =>
            update.mutate({ policy: checked ? "allow" : "deny", confirm: false })
          }
        />
      </div>

      {preflight && (
        <AlertDialog
          open
          onOpenChange={(open) => {
            if (!open) setPreflight(null);
          }}
        >
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>
                {t(($) => $.sharing_governance.policy.preflight_title)}
              </AlertDialogTitle>
              <AlertDialogDescription>
                {t(($) => $.sharing_governance.policy.preflight_description)}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <div
              data-testid="policy-preflight-list"
              className="max-h-64 space-y-3 overflow-y-auto text-caption"
            >
              <section className="space-y-1">
                <h4 className="font-medium">
                  {t(($) => $.sharing_governance.policy.preflight_agents)}
                </h4>
                <ul className="space-y-1">
                  {preflight.affectedAgents.map((agent) => (
                    <li
                      key={agent.agentId}
                      className="flex flex-wrap items-center gap-x-2 text-muted-foreground"
                    >
                      <span className="text-foreground">{agent.name}</span>
                      <span>· {agent.sourceWorkspaceName}</span>
                    </li>
                  ))}
                </ul>
              </section>
              {preflight.affectedAutomations.length > 0 && (
                <section className="space-y-1">
                  <h4 className="font-medium">
                    {t(($) => $.sharing_governance.policy.preflight_automations)}
                  </h4>
                  <ul className="space-y-1">
                    {preflight.affectedAutomations.map((automation) => (
                      <li
                        key={`${automation.kind}:${automation.id}`}
                        className="flex flex-wrap items-center gap-x-2 text-muted-foreground"
                      >
                        <span className="text-foreground">{automation.name}</span>
                        <span>· {automation.kind}</span>
                      </li>
                    ))}
                  </ul>
                </section>
              )}
            </div>
            <AlertDialogFooter>
              <AlertDialogCancel>
                {t(($) => $.sharing_governance.policy.preflight_cancel)}
              </AlertDialogCancel>
              <AlertDialogAction
                variant="destructive"
                disabled={update.isPending}
                onClick={() =>
                  update.mutate({ policy: "deny", confirm: true })
                }
              >
                {t(($) => $.sharing_governance.policy.preflight_confirm)}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      )}
    </section>
  );
}
