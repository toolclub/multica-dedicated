// @vitest-environment node
import { expect, it } from "vitest";
import { onIssueUpdated } from "../../issues/ws-updaters";
import { issueKeys } from "../../issues/queries";
import { QueryClient } from "@tanstack/react-query";
import { invalidateWorkflowIssueQueries, invalidateWorkflowProposal } from "./ws-updaters";
import { documentSchema, workflowExecutionSchema } from "./schema";
import { workflowKeys, workflowReferencesOptions, workflowTemplatesOptions } from "./queries";

it("refreshes only the completed chat's proposal and execution without discarding cached content", () => {
  const client=new QueryClient();
  const current=workflowReferencesOptions("ws",{chatSessionId:"chat"}).queryKey;
  const other=workflowReferencesOptions("ws",{chatSessionId:"other"}).queryKey;
  const anotherWorkspace=workflowReferencesOptions("other-ws",{chatSessionId:"chat"}).queryKey;
  const data=[documentSchema.parse({id:"doc",name:"Retained plan",workspace_id:"ws",kind:"reference",version:1,graph:{nodes:[],edges:[]},created_at:"now",updated_at:"now"})];
  for(const key of [current,other,anotherWorkspace])client.setQueryData(key,data);
  const execution=workflowKeys.execution("ws","doc");client.setQueryData(execution,{state:"unconfirmed"});
  invalidateWorkflowProposal(client,"ws","chat");
  expect(client.getQueryState(current)?.isInvalidated).toBe(true);
  expect(client.getQueryState(execution)?.isInvalidated).toBe(true);
  expect(client.getQueryState(other)?.isInvalidated).toBe(false);
  expect(client.getQueryState(anotherWorkspace)?.isInvalidated).toBe(false);
  expect(client.getQueryData(current)).toEqual(data);
  client.clear();
});

it("ignores unrelated native issue activity and targets cached node execution only", () => {
  const client = new QueryClient();
  const first = workflowKeys.execution("ws", "first");
  const second = workflowKeys.execution("ws", "second");
  const data = (id: string) =>
    workflowExecutionSchema.parse({
      state: "active",
      version: 1,
      plan_hash: "hash",
      nodes: [{ node_id: "node", round: 1, state: "running", issue_id: id }],
    });
  client.setQueryData(first, data("linked"));
  client.setQueryData(second, data("other"));
  invalidateWorkflowIssueQueries(client, "ws", { id: "unrelated" });
  expect(client.getQueryState(first)?.isInvalidated).toBe(false);
  expect(client.getQueryState(second)?.isInvalidated).toBe(false);
  invalidateWorkflowIssueQueries(client, "ws", { id: "linked" });
  expect(client.getQueryState(first)?.isInvalidated).toBe(true);
  expect(client.getQueryState(second)?.isInvalidated).toBe(false);
  client.clear();
});

it("discovers first external bindings through the cached owner without workspace-wide invalidation", () => {
  const client = new QueryClient();
  const owner = workflowReferencesOptions("ws", { issueId: "parent" });
  const other = workflowReferencesOptions("ws", { issueId: "other-parent" });
  client.setQueryData(owner.queryKey, []);
  client.setQueryData(other.queryKey, []);
  expect(owner.refetchOnWindowFocus).toBe("always");
  invalidateWorkflowIssueQueries(client, "ws", { id: "parent" });
  expect(client.getQueryState(owner.queryKey)?.isInvalidated).toBe(true);
  expect(client.getQueryState(other.queryKey)?.isInvalidated).toBe(false);
  client.clear();
});

it("handles same-revision binding events before ordinary issue deduplication without changing issue data", () => {
  const client = new QueryClient();
  const key = workflowReferencesOptions("ws", { issueId: "parent" }).queryKey;
  const other = workflowReferencesOptions("ws", {
    issueId: "unrelated",
  }).queryKey;
  const issue = {
    id: "parent",
    revision: 8,
    title: "Unchanged",
    status: "todo",
    status_category: "unstarted" as const,
  };
  client.setQueryData(issueKeys.detail("ws", "parent"), issue);
  client.setQueryData(key, []);
  client.setQueryData(other, []);
  onIssueUpdated(client, "ws", issue);
  expect(client.getQueryState(key)?.isInvalidated).toBe(true);
  expect(client.getQueryState(other)?.isInvalidated).toBe(false);
  expect(client.getQueryData(issueKeys.detail("ws", "parent"))).toEqual(issue);
  client.clear();
});

it("refreshes the template library on a fast reply in the editor or chat history, without fetching execution", () => {
  const client = new QueryClient();
  const templates = workflowTemplatesOptions("ws").queryKey;
  const execution = workflowKeys.execution("ws", "doc");
  client.setQueryData(templates, []);
  client.setQueryData(execution, {});
  client.setQueryData([...workflowKeys.panel("ws", "template"), "doc"], "panel");
  invalidateWorkflowProposal(client, "ws", "unrelated");
  expect(client.getQueryState(templates)?.isInvalidated).toBe(false);
  invalidateWorkflowProposal(client, "ws", "panel");
  expect(client.getQueryState(templates)?.isInvalidated).toBe(true);
  client.setQueryData(templates, []);
  client.setQueryData(workflowReferencesOptions("ws", { chatSessionId: "history" }).queryKey, [
    documentSchema.parse({
      id: "doc", kind: "template", panel_chat: true, workspace_id: "ws", name: "Directory",
      version: 1, graph: { nodes: [], edges: [] }, created_at: "now", updated_at: "now",
    }),
  ]);
  invalidateWorkflowProposal(client, "ws", "history");
  expect(client.getQueryState(templates)?.isInvalidated).toBe(true);
  expect(client.getQueryState(execution)?.isInvalidated).toBe(false);
});
