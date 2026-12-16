import "../../test/workflow-i18n";
import { expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { onIssueUpdated } from "@multica/core/issues/ws-updaters";
import { workflowExecutionOptions } from "@multica/core/seeyon/workflows";
import { WorkflowExecutionControls, WorkflowNodeExecutionControls } from "./execution-controls";
const request=vi.hoisted(()=>vi.fn());
const getIssue=vi.hoisted(()=>vi.fn());
vi.mock("@multica/core/api",async()=>({...(await vi.importActual("@multica/core/api")),api:{requestJSON:request,getIssue}}));

it("refreshes the final worker result within five seconds after an earlier issue event without per-node requests",async()=>{
  vi.useFakeTimers();
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  let stage:"running"|"review"|"accepted"="running";
  request.mockImplementation(async()=>({state:stage === "accepted" ? "completed":"active",version:1,plan_hash:"hash",confirmed_by:"alice",allowed_actions:[],nodes:[{node_id:"node",round:1,state:stage,issue_id:"child",allowed_actions:stage === "review" ? ["accept"]:[]}],issue_facts:[{id:"child",status:stage === "running" ? "in_progress":"in_review",revision:1}]}));
  function Progress(){
    const query=useQuery(workflowExecutionOptions("ws","doc"));
    return <><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={query.data} isPending={query.isPending} isError={query.isError} onRetry={()=>{void query.refetch();}} readOnly={false} dirty={false}/>{query.data && <WorkflowNodeExecutionControls wsId="ws" referenceId="doc" execution={query.data} nodeId="node" disabled={false}/>}</>;
  }
  const view=render(<QueryClientProvider client={client}><Progress/></QueryClientProvider>);
  try {
    await act(async()=>{await vi.advanceTimersByTimeAsync(1);});
    expect(screen.queryByRole("button",{name:"Accept this round"})).not.toBeInTheDocument();
    // Native issue events can arrive before the coordination worker commits.
    await act(async()=>{onIssueUpdated(client,"ws",{id:"child",status:"in_review"});await vi.advanceTimersByTimeAsync(1);});
    expect(screen.queryByRole("button",{name:"Accept this round"})).not.toBeInTheDocument();
    stage="review";
    await act(async()=>{await vi.advanceTimersByTimeAsync(5_000);});
    expect(screen.getByRole("button",{name:"Accept this round"})).toBeEnabled();
    stage="accepted";
    await act(async()=>{await vi.advanceTimersByTimeAsync(5_000);});
    expect(screen.getByText("Workflow complete")).toBeInTheDocument();
    expect(request.mock.calls.every(([path])=>String(path).endsWith("/execution"))).toBe(true);
    expect(request.mock.calls.length).toBeGreaterThanOrEqual(4);
    expect(getIssue).not.toHaveBeenCalled();
  } finally {view.unmount();client.clear();vi.useRealTimers();}
});
