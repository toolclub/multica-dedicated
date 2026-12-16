"use client";

import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { isSharedBuiltinAgent } from "@multica/core/agents";
import { useAuthStore } from "@multica/core/auth";
import { useModalStore } from "@multica/core/modals";
import { isMikaAgent } from "@multica/core/onboarding";
import { useWorkspacePaths } from "@multica/core/paths";
import { canEditAgent } from "@multica/core/permissions";
import { findWorkflowMika } from "@multica/core/seeyon/workflows";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";

export function useRequirementMikaAccess(wsId: string, enabled = true) {
  const userId = useAuthStore(state => state.user?.id ?? null);
  const agents = useQuery({...agentListOptions(wsId), enabled: enabled && !!wsId});
  const members = useQuery({...memberListOptions(wsId), enabled: enabled && !!wsId});
  if (agents.isError || members.isError) {
    return {
      state: "error" as const,
      retry: () => {
        if (agents.isError) void agents.refetch();
        if (members.isError) void members.refetch();
      },
    };
  }
  if (!agents.isSuccess || !members.isSuccess) return {state: "loading" as const};
  const member = {userId, role: members.data.find(row => row.user_id === userId)?.role ?? null};
  if (findWorkflowMika(agents.data, member)) return {state: "ready" as const};

  const unbound = findWorkflowMika(agents.data, member, "unbound");
  if (unbound) {
    const editable = !isSharedBuiltinAgent(unbound) && canEditAgent(unbound, member).allowed;
    return {state: "unbound" as const, editableId: editable ? unbound.id : undefined};
  }
  return agents.data.some(isMikaAgent) ? {state: "restricted" as const} : {state: "missing" as const};
}

export function RequirementMikaNotice({
  access,
  offerIssue = false,
}: {
  access: ReturnType<typeof useRequirementMikaAccess>;
  offerIssue?: boolean;
}) {
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  if (access.state === "ready") return null;
  const copy = {
    loading: t($ => $.requirementStart.checkMika),
    error: t($ => $.requirementStart.mikaLookupFailed),
    missing: t($ => $.requirementStart.mikaMissing),
    unbound: t($ => $.requirementStart.mikaUnbound),
    restricted: t($ => $.requirementStart.mikaRestricted),
  };
  return (
    <div className="flex flex-wrap items-center gap-2 rounded-md bg-muted px-3 py-2 text-body-sm">
      <p role="status" className="min-w-0 flex-1 basis-full">{copy[access.state]}</p>
      {access.state === "missing" && (
        <AppLink className={buttonVariants({size:"sm", variant:"outline"})} href={paths.runtimes()}>
          {t($ => $.requirementStart.viewRuntimes)}
        </AppLink>
      )}
      {access.state === "unbound" && access.editableId && (
        <AppLink className={buttonVariants({size:"sm", variant:"outline"})} href={`${paths.agentDetail(access.editableId)}?view=general`}>
          {t($ => $.requirementStart.configureMika)}
        </AppLink>
      )}
      {access.state === "error" && (
        <Button size="sm" variant="outline" onClick={access.retry}>{t($ => $.editor.retry)}</Button>
      )}
      {offerIssue && access.state !== "loading" && (
        <Button size="sm" onClick={() => useModalStore.getState().open("create-issue")}>
          {t($ => $.requirementStart.createIssue)}
        </Button>
      )}
    </div>
  );
}

export function RequirementChatTarget({wsId, children}: {wsId: string; children: ReactNode}) {
  const access = useRequirementMikaAccess(wsId);
  if (access.state === "ready") return children;
  return (
    <div className="mx-auto my-auto w-full max-w-md p-4">
      <RequirementMikaNotice access={access} offerIssue/>
    </div>
  );
}
