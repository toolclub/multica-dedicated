"use client";

// Receiver-side governance roster for cross-workspace shared agents
// (spec FR8/FR13, contract 1/2/3). The roster itself is owner/admin only: the
// component refuses to fetch it for anyone else, so a future mount cannot leak
// usage numbers or the credential surface to a member. It renders exactly the
// contract's governance fields — never the publisher's other configuration
// fields or any values.
//
// Sub-requirement 10 adds one member-readable part to the same block: the
// credential-destination audit. The server scopes it by role, so a member sees
// their own outbound use beside the no-access notice instead of an empty tab.
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Ban, Loader2, Trash2, Undo2 } from "@multica/ui/icons";
import {
  governanceListOptions,
  sharingApi,
  sharingKeys,
  type GovernanceEntry,
  type ShareStatus,
} from "@multica/core/seeyon/sharing";
import { useCurrentMember } from "@multica/core/permissions";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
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
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { failureReasonLabel } from "../../agents/components/tabs/task-failure";
import { CredentialPolicySwitch } from "./credential-policy-switch";
import { CredentialUsageList } from "./credential-usage-list";
import { PolicySwitch } from "./policy-switch";

const DASH = "—";

function sharerLeftHintId(agentId: string) {
  return `governance-sharer-left-hint-${agentId}`;
}

function builtinHintId(agentId: string) {
  return `governance-builtin-hint-${agentId}`;
}

export function GovernanceList({ wsId }: { wsId: string }) {
  const { t } = useT("agents");
  const { role } = useCurrentMember(wsId);
  const canGovern = role === "owner" || role === "admin";
  const query = useQuery(governanceListOptions(wsId, canGovern));

  if (!canGovern) {
    // A plain member cannot govern foreign agents, but the credential audit is
    // member-readable and scoped server-side to their own rows (spec CU-2), so
    // the block is not hidden outright.
    return (
      <div className="space-y-4">
        <p
          data-testid="governance-no-access"
          className="text-caption text-muted-foreground"
        >
          {t(($) => $.sharing_governance.no_access)}
        </p>
        <CredentialUsageList wsId={wsId} />
      </div>
    );
  }

  const entries = query.data ?? [];

  return (
    <div className="space-y-4">
      <PolicySwitch wsId={wsId} />
      <CredentialPolicySwitch wsId={wsId} />
      <CredentialUsageList wsId={wsId} />

      {query.isPending ? (
        <p className="text-caption text-muted-foreground" role="status">
          {t(($) => $.sharing_governance.list.loading)}
        </p>
      ) : query.isError ? (
        <p className="text-caption text-destructive" role="alert">
          {t(($) => $.sharing_governance.list.load_failed)}
        </p>
      ) : entries.length === 0 ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.sharing_governance.list.empty)}
        </p>
      ) : (
        <ul className="space-y-3">
          {entries.map((entry) => (
            <GovernanceRow key={entry.agentId} wsId={wsId} entry={entry} />
          ))}
        </ul>
      )}
    </div>
  );
}

function GovernanceRow({
  wsId,
  entry,
}: {
  wsId: string;
  entry: GovernanceEntry;
}) {
  const { t } = useT("agents");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const queryClient = useQueryClient();
  const [confirmRemove, setConfirmRemove] = useState(false);

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: sharingKeys.all(wsId) });
    // The member-facing list carries the share status, so it is stale too.
    void queryClient.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });
    void queryClient.invalidateQueries({
      queryKey: workspaceKeys.agent(wsId, entry.agentId),
    });
    // seeyon: rejecting/lifting/removing changes the publisher's summary
    // status (active/rejected/revoked); refresh it under the publisher key.
    void queryClient.invalidateQueries({
      queryKey: sharingKeys.shareUsage(entry.sourceWorkspaceId, entry.agentId),
    });
  };

  const decide = useMutation({
    mutationFn: (status: ShareStatus) =>
      sharingApi.decideShare(entry.agentId, wsId, status),
    onSuccess: (_decision, status) => {
      toast.success(
        status === "rejected"
          ? t(($) => $.sharing_governance.actions.rejected_toast)
          : t(($) => $.sharing_governance.actions.lifted_toast),
      );
      invalidate();
    },
    onError: (error: Error) =>
      toast.error(
        error.message || t(($) => $.sharing_governance.actions.decision_failed),
      ),
  });

  const remove = useMutation({
    mutationFn: () => sharingApi.removeShare(entry.agentId, wsId),
    onSuccess: () => {
      setConfirmRemove(false);
      toast.success(t(($) => $.sharing_governance.actions.removed_toast));
      invalidate();
    },
    onError: (error: Error) =>
      toast.error(
        error.message || t(($) => $.sharing_governance.actions.remove_failed),
      ),
  });

  const rejected = entry.status === "rejected";
  const pending = decide.isPending || remove.isPending;
  const decisionLabel = entry.decidedAt
    ? rejected
      ? t(($) => $.sharing_governance.decided_rejected, {
          name: entry.decidedByName ?? t(($) => $.sharing_governance.unknown_admin),
          when: timeAgo(entry.decidedAt),
        })
      : t(($) => $.sharing_governance.decided_lifted, {
          name: entry.decidedByName ?? t(($) => $.sharing_governance.unknown_admin),
          when: timeAgo(entry.decidedAt),
        })
    : t(($) => $.sharing_governance.decided_none);

  return (
    <li data-testid="governance-row" className="rounded-lg border">
      <div className="flex flex-wrap items-start gap-3 border-b px-4 py-3">
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="min-w-0 truncate text-body font-medium">
              {entry.name}
            </span>
            {entry.isBuiltin && (
              <>
                <Badge
                  variant="secondary"
                  className="font-normal"
                  title={t(($) => $.sharing_governance.builtin_sharer_only_hint)}
                  aria-describedby={`${builtinHintId(entry.agentId)}`}
                >
                  {t(($) => $.sharing_governance.builtin_sharer_only)}
                </Badge>
                {/* title 对键盘与读屏不可达，同一句说明再挂一份给辅助技术。 */}
                <span id={builtinHintId(entry.agentId)} className="sr-only">
                  {t(($) => $.sharing_governance.builtin_sharer_only_hint)}
                </span>
              </>
            )}
            {entry.archived && (
              <Badge
                data-testid="governance-archived"
                variant="outline"
                className="font-normal"
              >
                {t(($) => $.sharing_governance.archived)}
              </Badge>
            )}
            {/* 分享人离开不改变状态：普通共享不依赖分享人的成员资格。 */}
            {entry.sharerLeft && (
              <>
                <Badge
                  data-testid="sharer-left"
                  variant="outline"
                  className="font-normal"
                  title={t(($) => $.sharing_governance.sharer_left_hint)}
                  aria-describedby={sharerLeftHintId(entry.agentId)}
                >
                  {t(($) => $.sharing_governance.sharer_left)}
                </Badge>
                {/* title 对键盘与读屏不可达，同一句说明再挂一份给辅助技术。 */}
                <span id={sharerLeftHintId(entry.agentId)} className="sr-only">
                  {t(($) => $.sharing_governance.sharer_left_hint)}
                </span>
              </>
            )}
            <Badge
              data-testid="governance-status"
              variant={rejected ? "destructive" : "outline"}
              className="font-normal"
            >
              {rejected
                ? t(($) => $.sharing_governance.status.rejected)
                : t(($) => $.sharing_governance.status.active)}
            </Badge>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {rejected ? (
            <Button
              data-testid="share-decision-lift"
              type="button"
              variant="outline"
              size="sm"
              disabled={pending}
              aria-busy={decide.isPending || undefined}
              onClick={() => decide.mutate("active")}
            >
              {decide.isPending ? (
                <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
              ) : (
                <Undo2 className="size-4" aria-hidden="true" />
              )}
              {t(($) => $.sharing_governance.actions.lift)}
            </Button>
          ) : (
            <Button
              data-testid="share-decision-reject"
              type="button"
              variant="outline"
              size="sm"
              disabled={pending}
              aria-busy={decide.isPending || undefined}
              onClick={() => decide.mutate("rejected")}
            >
              {decide.isPending ? (
                <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
              ) : (
                <Ban className="size-4" aria-hidden="true" />
              )}
              {t(($) => $.sharing_governance.actions.reject)}
            </Button>
          )}
          <Button
            data-testid="share-decision-remove"
            type="button"
            variant="outline"
            size="sm"
            disabled={pending}
            onClick={() => setConfirmRemove(true)}
          >
            <Trash2 className="size-4" aria-hidden="true" />
            {t(($) => $.sharing_governance.actions.remove)}
          </Button>
        </div>
      </div>

      <dl className="grid grid-cols-1 gap-x-6 gap-y-3 px-4 py-3 sm:grid-cols-2 xl:grid-cols-3">
        <Field label={t(($) => $.sharing_governance.columns.source_workspace)}>
          {entry.sourceWorkspaceName || DASH}
        </Field>
        <Field label={t(($) => $.sharing_governance.columns.shared_by)}>
          {entry.sharedByName ?? t(($) => $.sharing_governance.unknown_member)}
        </Field>
        <Field label={t(($) => $.sharing_governance.columns.created_at)}>
          {entry.createdAt ? timeAgo(entry.createdAt) : DASH}
        </Field>
        <Field label={t(($) => $.sharing_governance.columns.decision)}>
          {decisionLabel}
        </Field>
        <Field label={t(($) => $.sharing_governance.columns.calls)}>
          {entry.usage.calls.toLocaleString(locale)}
        </Field>
        <Field label={t(($) => $.sharing_governance.columns.last_used)}>
          {entry.usage.lastUsedAt ? timeAgo(entry.usage.lastUsedAt) : DASH}
        </Field>
        <Field label={t(($) => $.sharing_governance.columns.last_failure)}>
          {failureReasonLabel(entry.usage.lastFailureReason, t) ? (
            <span className="flex flex-col gap-0.5">
              <span>
                {failureReasonLabel(entry.usage.lastFailureReason, t)}
              </span>
              {entry.usage.lastFailureAt ? (
                <span
                  data-testid="governance-last-failure-at"
                  className="text-caption text-muted-foreground"
                >
                  {timeAgo(entry.usage.lastFailureAt)}
                </span>
              ) : null}
            </span>
          ) : (
            DASH
          )}
        </Field>
        <Field
          label={t(($) => $.sharing_governance.columns.variables)}
          className="sm:col-span-2 xl:col-span-1"
        >
          {entry.requiredVariables.length === 0 ? (
            DASH
          ) : (
            <span className="flex flex-wrap items-center gap-1.5">
              {entry.requiredVariables.map((name) => (
                <span
                  key={name}
                  className="rounded-xs border border-surface-border bg-surface-hover px-1 font-mono text-micro"
                >
                  {name}
                </span>
              ))}
              {entry.configuredVariableUsers !== null && (
                <span className="text-muted-foreground">
                  {entry.configuredVariableUsers === 0
                    ? t(($) => $.sharing_governance.configured_users_none)
                    : t(($) => $.sharing_governance.configured_users_count, {
                        count: entry.configuredVariableUsers,
                      })}
                </span>
              )}
            </span>
          )}
        </Field>
        <Field
          label={t(($) => $.sharing_governance.columns.credentials)}
          className="sm:col-span-2 xl:col-span-3"
        >
          {entry.credentialSurface.length === 0 ? (
            t(($) => $.sharing_governance.credentials_none)
          ) : (
            <ul data-testid="credential-surface" className="space-y-1.5">
              {entry.credentialSurface.map((surface, index) => (
                <li
                  key={`${surface.address}:${surface.injection}:${index}`}
                  className="flex flex-wrap items-center gap-x-2 gap-y-1"
                >
                  <span className="font-mono">{surface.address}</span>
                  <span className="text-muted-foreground">
                    · {surface.injection}
                  </span>
                  {surface.names.map((name) => (
                    <span
                      key={name}
                      className="rounded-xs border border-surface-border bg-surface-hover px-1 font-mono text-micro"
                    >
                      {name}
                    </span>
                  ))}
                  {surface.deployment && (
                    <Badge
                      variant="secondary"
                      className="font-normal"
                      title={t(
                        ($) => $.sharing_governance.credentials_deployment_hint,
                      )}
                    >
                      {t(($) => $.sharing_governance.credentials_deployment)}
                    </Badge>
                  )}
                </li>
              ))}
            </ul>
          )}
        </Field>
      </dl>

      <AlertDialog open={confirmRemove} onOpenChange={setConfirmRemove}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.sharing_governance.actions.remove_confirm_title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.sharing_governance.actions.remove_confirm_description, {
                name: entry.name,
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>
              {t(($) => $.sharing_governance.actions.remove_confirm_cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={remove.isPending}
              onClick={() => remove.mutate()}
            >
              {t(($) => $.sharing_governance.actions.remove_confirm_confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </li>
  );
}

function Field({
  label,
  className,
  children,
}: {
  label: string;
  className?: string;
  children: React.ReactNode;
}) {
  return (
    <div className={cn("min-w-0 space-y-1", className)}>
      <dt className="text-micro font-medium text-muted-foreground">{label}</dt>
      <dd className="min-w-0 text-caption">{children}</dd>
    </div>
  );
}
