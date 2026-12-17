import type { QueryClient } from "@tanstack/react-query";
import { workflowKeys, workflowTemplatesOptions } from "./queries";
import type {
  WorkflowDocument,
  WorkflowExecution,
  WorkflowIssueFact,
} from "./schema";

/** Follow cached owners and nodes, including empty owner queries awaiting a bind. */
export function invalidateWorkflowIssueQueries(
  client: QueryClient,
  workspaceId: string,
  issue: { id: string; parent_issue_id?: string | null },
) {
  const queries = client
    .getQueryCache()
    .findAll({ queryKey: workflowKeys.all(workspaceId) });
  const documents = new Map<string, WorkflowDocument>();
  for (const query of queries) {
    if (query.queryKey[3] === "references" && Array.isArray(query.state.data)) {
      for (const document of query.state.data as WorkflowDocument[])
        documents.set(document.id, document);
    } else if (query.queryKey[3] === "reference" && query.state.data) {
      const document = query.state.data as WorkflowDocument;
      documents.set(document.id, document);
    }
  }
  const related = (document?: WorkflowDocument) =>
    !!document &&
    (document.issueId === issue.id ||
      document.issueId === issue.parent_issue_id ||
      [
        ...(document.graph?.nodes ?? []),
        ...(document.activeGraph?.nodes ?? []),
      ].some((node) => node.issueId === issue.id));
  for (const query of queries) {
    const kind = query.queryKey[3];
    let matches = false;
    if (kind === "references") {
      const ownerId = query.queryKey[5];
      matches =
        ownerId === issue.id ||
        (!!issue.parent_issue_id && ownerId === issue.parent_issue_id) ||
        (Array.isArray(query.state.data) &&
          (query.state.data as WorkflowDocument[]).some(related));
    } else if (kind === "execution") {
      const data = query.state.data as WorkflowExecution | undefined;
      matches =
        related(documents.get(String(query.queryKey[4]))) ||
        !!data?.nodes?.some((node) => node.issueId === issue.id) ||
        !!data?.issueFacts?.some((fact) => fact.id === issue.id);
    } else if (kind === "status-contexts") {
      const issueIds = query.queryKey[4];
      matches = Array.isArray(issueIds) && issueIds.includes(issue.id);
    } else if (kind === "issue-facts") {
      matches =
        (Array.isArray(query.queryKey[4]) &&
          query.queryKey[4].includes(issue.id)) ||
        (Array.isArray(query.state.data) &&
          (query.state.data as WorkflowIssueFact[]).some(
            (fact) => fact.id === issue.id,
          ));
    } else if (kind === "reference") {
      matches = related(query.state.data as WorkflowDocument | undefined);
    }
    if (matches)
      void client.invalidateQueries({ queryKey: query.queryKey, exact: true });
  }
}

/** A completed reply can make its prepared plan confirmable without changing the graph. */
export function invalidateWorkflowProposal(client: QueryClient, wsId: string | null, chatSessionId: string | undefined): void {
  if (!wsId || !chatSessionId) return;
  const queryKey = [...workflowKeys.all(wsId), "references", chatSessionId];
  // A fast reply may finish before the editor observes the pending task.
  let inTemplate = client.getQueriesData<string>({ queryKey: workflowKeys.panel(wsId, "template") })
    .some(([, session]) => session === chatSessionId);
  for (const [, data] of client.getQueriesData({ queryKey })) {
    if (!Array.isArray(data)) continue;
    for (const document of data) {
      if (document?.kind === "template" && document.panelChat) {
        inTemplate = true;
      } else if (document && typeof document.id === "string") {
        void client.invalidateQueries({ queryKey: workflowKeys.execution(wsId, document.id) });
      }
    }
  }
  if (inTemplate) void client.invalidateQueries({ queryKey: workflowTemplatesOptions(wsId).queryKey });
  void client.invalidateQueries({ queryKey });
}
