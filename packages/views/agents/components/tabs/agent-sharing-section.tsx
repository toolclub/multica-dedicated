"use client";

// Cross-workspace agent sharing (spec: simplified sharing). Publisher side:
// pick a workspace, list current shares, revoke. Receiving side: a read-only
// card whose owner/admin may remove the agent from this workspace.
import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Check, ChevronDown, Loader2, Search, Network as Share2, UserMinus } from "@multica/ui/icons";
import { matchesPinyin } from "../../../editor/extensions/pinyin-match";
import { api, ApiError } from "@multica/core/api";
import type { Agent } from "@multica/core/types";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { workspaceKeys, workspaceListOptions } from "@multica/core/workspace/queries";
// seeyon: cost attribution (agent-sharing-cost) — summary query key.
import { sharingKeys } from "@multica/core/seeyon/sharing";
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
import { Label } from "@multica/ui/components/ui/label";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@multica/ui/components/ui/command";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { useTimeAgo, useT } from "../../../i18n";
import { PublisherShareUsage } from "../../../seeyon/sharing/publisher-share-usage";

export function AgentSharingSection({ agent }: { agent: Agent }) {
  const { t } = useT("settings");
  const timeAgo = useTimeAgo();
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  const user = useAuthStore((s) => s.user);
  const { role } = useCurrentMember(wsId);
  const [granteeID, setGranteeID] = useState("");
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [confirmShare, setConfirmShare] = useState(false);

  const isForeign = agent.workspace_id !== wsId;
  const isAdmin = role === "owner" || role === "admin";
  const isGlobal = agent.is_global === true;
  const canPublish = isAdmin || (!!user?.id && agent.owner_id === user.id);
  const canRemoveHere = isForeign && isAdmin && !isGlobal;

  const shares = useQuery({
    queryKey: ["agent-shares", agent.id],
    queryFn: () => api.listAgentShares(agent.id),
    enabled: !isForeign,
  });
  const workspaces = useQuery({
    ...workspaceListOptions(),
    staleTime: 60_000,
    enabled: !isForeign,
  });

  // Refreshing only the CURRENT workspace's list left the receiving
  // workspace stale: a member who had already loaded it kept the cached list
  // (without the agent) until something else invalidated it. Every workspace
  // whose access changed is refreshed too.
  const invalidate = (affectedWorkspaceIds: string[] = []) => {
    void queryClient.invalidateQueries({ queryKey: ["agent-shares", agent.id] });
    void queryClient.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });
    // seeyon: the summary's row set is derived from runs, so sharing or
    // revoking changes it too (a new target row appears / the last one becomes
    // revoked). Its query lives in the PUBLISHER workspace, which is also the
    // right key when the receiver removes the share.
    void queryClient.invalidateQueries({
      queryKey: sharingKeys.shareUsage(agent.workspace_id, agent.id),
    });
    for (const id of affectedWorkspaceIds) {
      if (id) {
        void queryClient.invalidateQueries({ queryKey: workspaceKeys.agents(id) });
      }
    }
  };

  const workspaceName = (id: string) =>
    workspaces.data?.find((ws) => ws.id === id)?.name ?? id;

  const create = useMutation({
    mutationFn: () => {
      // Defense in depth: a stale selection (e.g. the workspace was just
      // revoked and the picker kept the old value) must not reach the API as
      // an empty/again-shared id — that is the "invalid workspace_id" report.
      if (!granteeID) throw new Error(t(($) => $.sharing.grantee_required));
      return api.createAgentShare(agent.id, granteeID);
    },
    onSuccess: () => {
      toast.success(
        t(($) => $.sharing.added, { workspace: workspaceName(granteeID) }),
      );
      setGranteeID("");
      invalidate([granteeID]);
    },
    // The target workspace refusing foreign agents (409) is the one refusal the
    // publisher can act on, so it gets a translated line instead of the raw
    // server string.
    onError: (e: Error) =>
      toast.error(
        e instanceof ApiError && e.status === 409
          ? t(($) => $.sharing.target_policy_denied)
          : e.message || t(($) => $.sharing.add_failed),
      ),
  });

  const revoke = useMutation({
    mutationFn: (workspaceID: string) =>
      api.deleteAgentShare(agent.id, workspaceID),
    onSuccess: (_data, workspaceID) => {
      toast.success(t(($) => $.sharing.revoked));
      // Drop any stale selection so the Share button cannot re-submit the id
      // the user just removed.
      setGranteeID("");
      invalidate([workspaceID]);
    },
    onError: (e: Error) =>
      toast.error(e.message || t(($) => $.sharing.revoke_failed)),
  });

  const remove = useMutation({
    mutationFn: () => api.removeWorkspaceShare(wsId, agent.id),
    onSuccess: () => {
      toast.success(t(($) => $.sharing.removed));
      invalidate();
    },
    onError: (e: Error) =>
      toast.error(e.message || t(($) => $.sharing.remove_failed)),
  });

  useEffect(() => {
    if (!isForeign && shares.isError) {
      toast.error(t(($) => $.sharing.shares_load_failed));
    }
  }, [isForeign, shares.isError, t]);

  const removeDialog = (
    <AlertDialog open={confirmRemove} onOpenChange={setConfirmRemove}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {t(($) => $.sharing.remove_confirm_title)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $.sharing.remove_confirm_description, {
              name: agent.name,
            })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>
            {t(($) => $.sharing.remove_confirm_cancel)}
          </AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            onClick={() => remove.mutate()}
          >
            {t(($) => $.sharing.remove_confirm_confirm)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );

  const requiredVariables = agent.required_variables ?? [];
  const shareVarsDialog = (
    <AlertDialog open={confirmShare} onOpenChange={setConfirmShare}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {t(($) => $.sharing.share_vars_confirm_title)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $.sharing.share_vars_confirm_description, {
              workspace: workspaceName(granteeID),
              variables: requiredVariables.join(", "),
            })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>
            {t(($) => $.sharing.share_vars_confirm_cancel)}
          </AlertDialogCancel>
          <AlertDialogAction onClick={() => create.mutate()}>
            {t(($) => $.sharing.share_vars_confirm_action)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );

  if (isForeign) {
    return (
      <>
        <section className="rounded-lg border">
          <div className="flex items-start gap-3 p-4">
            <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground">
              <Share2 className="h-4 w-4" />
            </span>
            <div className="min-w-0 flex-1 space-y-1">
              <h3 className="text-body font-medium">
                {t(($) => $.sharing.received_title)}
              </h3>
              <p className="text-caption leading-relaxed text-muted-foreground">
                {isGlobal
                  ? t(($) => $.sharing.global_hint)
                  : t(($) => $.sharing.received_hint)}
              </p>
            </div>
          </div>
          {canRemoveHere ? (
            <div className="border-t px-4 py-3">
              <Button
                variant="outline"
                size="sm"
                disabled={remove.isPending}
                onClick={() => setConfirmRemove(true)}
              >
                {remove.isPending ? (
                  <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                ) : (
                  <UserMinus className="size-4" aria-hidden="true" />
                )}
                {t(($) => $.sharing.remove_action)}
              </Button>
            </div>
          ) : null}
        </section>
        {removeDialog}
      </>
    );
  }

  const rows = shares.data ?? [];
  const sharedIDs = new Set(rows.map((row) => row.workspace_id));
  const candidates = (workspaces.data ?? []).filter(
    (ws) => ws.id !== agent.workspace_id && !sharedIDs.has(ws.id),
  );

  return (
    <section className="rounded-lg border">
      <div className="flex items-start gap-3 p-4">
        <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground">
          <Share2 className="h-4 w-4" />
        </span>
        <div className="min-w-0 flex-1 space-y-1">
          <h3 className="text-body font-medium">
            {t(($) => $.sharing.share_title)}
          </h3>
          <p className="text-caption leading-relaxed text-muted-foreground">
            {t(($) => $.sharing.share_scope_hint)}
          </p>
        </div>
      </div>

      <div className="space-y-3 border-t px-4 py-3">
        {canPublish ? (
          <div className="flex flex-wrap items-end gap-2">
            <div className="grid min-w-56 flex-1 gap-1.5">
              <Label htmlFor={`share-grantee-${agent.id}`}>
                {t(($) => $.sharing.grantee_label)}
              </Label>
              <WorkspaceSearchSelect
                agentId={agent.id}
                candidates={candidates}
                value={granteeID}
                onChange={setGranteeID}
              />
            </div>
            <Button
              disabled={create.isPending || granteeID.length === 0}
              onClick={() =>
                (agent.required_variables?.length ?? 0) > 0
                  ? setConfirmShare(true)
                  : create.mutate()
              }
            >
              {create.isPending ? (
                <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
              ) : (
                <Share2 className="size-4" aria-hidden="true" />
              )}
              {t(($) => $.sharing.add_action)}
            </Button>
          </div>
        ) : null}

        {shares.isLoading ? (
          <div className="flex items-center gap-2 text-muted-foreground">
            <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
            {t(($) => $.issue_statuses.loading)}
          </div>
        ) : rows.length === 0 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.sharing.shares_empty)}
          </p>
        ) : (
          <ul className="space-y-1">
            {rows.map((row) => (
              <li
                key={row.workspace_id}
                className="flex flex-wrap items-center justify-between gap-3 rounded-md border px-3 py-2"
              >
                <div className="min-w-0">
                  <p className="truncate text-body">
                    {workspaceName(row.workspace_id)}
                  </p>
                  {row.created_at ? (
                    <p className="text-caption text-muted-foreground">
                      {timeAgo(row.created_at)}
                    </p>
                  ) : null}
                </div>
                {canPublish ? (
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label={t(($) => $.sharing.revoke_action, {
                      workspace: workspaceName(row.workspace_id),
                    })}
                    disabled={revoke.isPending}
                    onClick={() => revoke.mutate(row.workspace_id)}
                  >
                    <UserMinus className="size-4" aria-hidden="true" />
                  </Button>
                ) : null}
              </li>
            ))}
          </ul>
        )}

        {/* seeyon: always mount — a revoked share deletes the live row but its
            history must keep the block visible (COST-10). The component itself
            decides whether it may request and whether there is anything to
            show. */}
        <PublisherShareUsage
          agent={agent}
          hasLiveShares={rows.length > 0}
          className="mt-1"
        />
      </div>

      {removeDialog}
      {shareVarsDialog}
    </section>
  );
}


// Exported for tests: the fuzzy-match predicate is the actual behaviour this
// picker adds (name substring + pinyin), so it gets its own unit tests instead
// of driving a jsdom popover.
export function filterWorkspaceCandidates(
  candidates: { id: string; name: string }[],
  query: string,
): { id: string; name: string }[] {
  const q = query.trim().toLowerCase();
  if (!q) return candidates;
  return candidates.filter(
    (ws) => ws.name.toLowerCase().includes(q) || matchesPinyin(ws.name, q),
  );
}

// Searchable workspace picker for sharing: the plain Select made picking a
// workspace out of a long list a scroll hunt, so this is the same
// Popover + Command pattern the pickers use, filtering by name (including
// pinyin) as you type.
function WorkspaceSearchSelect({
  agentId,
  candidates,
  value,
  onChange,
}: {
  agentId: string;
  candidates: { id: string; name: string }[];
  value: string;
  onChange: (id: string) => void;
}) {
  const { t } = useT("settings");
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");

  const filtered = filterWorkspaceCandidates(candidates, query);
  const selected = candidates.find((ws) => ws.id === value) ?? null;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            id={`share-grantee-${agentId}`}
            variant="outline"
            aria-expanded={open}
            className="w-full justify-between font-normal"
          >
            <span className="flex min-w-0 items-center gap-2 truncate">
              <Search className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
              {selected ? (
                <span className="truncate">{selected.name}</span>
              ) : (
                <span className="truncate text-muted-foreground">
                  {t(($) => $.sharing.grantee_pick_placeholder)}
                </span>
              )}
            </span>
            <ChevronDown className="size-4 shrink-0 opacity-50" aria-hidden="true" />
          </Button>
        }
      />
      <PopoverContent className="w-(--radix-popover-trigger-width) p-0" align="start">
        <Command shouldFilter={false}>
          <CommandInput
            placeholder={t(($) => $.sharing.grantee_search_placeholder)}
            value={query}
            onValueChange={setQuery}
          />
          <CommandList>
            <CommandEmpty>
              {t(($) => $.sharing.grantee_search_empty)}
            </CommandEmpty>
            <CommandGroup>
              {filtered.map((ws) => (
                <CommandItem
                  key={ws.id}
                  value={ws.id}
                  onSelect={() => {
                    onChange(ws.id === value ? "" : ws.id);
                    setOpen(false);
                    setQuery("");
                  }}
                >
                  <Check
                    className={`size-4 shrink-0 ${
                      ws.id === value ? "opacity-100" : "opacity-0"
                    }`}
                    aria-hidden="true"
                  />
                  <span className="truncate">{ws.name}</span>
                </CommandItem>
              ))}
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}
