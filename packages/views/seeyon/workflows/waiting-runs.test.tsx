import "../../test/workflow-i18n";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { workflowExecutionSchema } from "@multica/core/seeyon/workflows";
import { WorkflowWaitingRuns } from "./waiting-runs";

vi.mock("@multica/core/paths", async () => ({ ...await vi.importActual("@multica/core/paths"), useWorkspacePaths:()=>({issueDetail:(id:string)=>`/ws/issues/${id}`,runtimeDetail:(id:string)=>`/ws/runtimes/${id}`})}));
vi.mock("../../navigation",()=>({AppLink:({href,children,...props}:{href:string;children:ReactNode})=><a href={href} {...props}>{children}</a>}));
afterEach(()=>vi.useRealTimers());
it("identifies the exact run, runtime and issue and keeps its waiting time current",()=>{
  vi.useFakeTimers();vi.setSystemTime(new Date("2026-11-12T12:05:00Z"));
  const execution=workflowExecutionSchema.parse({state:"active",version:1,plan_hash:"h",nodes:[],waiting_runs:[{task_id:"run-12345678",node_id:"build",issue_id:"issue",issue_identifier:"WORK-12",agent_name:"Frontend",runtime_id:"runtime",runtime_label:"Shared Codex",waiting_since:"2026-11-12T12:00:00Z"}]});
  render(<WorkflowWaitingRuns runs={execution.waitingRuns}/>);
  expect(screen.getByRole("list",{name:"Runs waiting to stop"})).toBeInTheDocument();
  expect(screen.getByText("Frontend")).toBeInTheDocument();
  expect(screen.getByText("Run 12345678")).toHaveAttribute("title","run-12345678");
  expect(screen.getByText("Shared Codex")).toBeInTheDocument();
  expect(screen.queryByRole("link",{name:"Shared Codex"})).not.toBeInTheDocument();
  expect(screen.getByRole("link",{name:"Open issue: WORK-12"})).toHaveAttribute("href","/ws/issues/WORK-12");
  expect(screen.getByText("Waiting 5 min")).toBeInTheDocument();
  act(()=>vi.advanceTimersByTime(60_000));
  expect(screen.getByText("Waiting 6 min")).toBeInTheDocument();
});
it("does not invent a runtime, issue destination or duration when details are missing",()=>{
  const execution=workflowExecutionSchema.parse({state:"active",version:1,plan_hash:"h",nodes:[],waiting_runs:[{task_id:"run-12345678",waiting_since:"invalid"}]});
  render(<WorkflowWaitingRuns runs={execution.waitingRuns}/>);
  expect(screen.getByText("Run 12345678")).toBeInTheDocument();
  expect(screen.queryByRole("link")).not.toBeInTheDocument();
  expect(screen.queryByText(/Waiting .* min/)).not.toBeInTheDocument();
});
