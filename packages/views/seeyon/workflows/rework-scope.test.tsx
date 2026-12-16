import { fireEvent, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { graphSchema, workflowExecutionSchema } from "@multica/core/seeyon/workflows";
import { renderWithI18n } from "../../test/i18n";
import { ReworkScope } from "./rework-scope";
import type { ReactNode } from "react";

vi.mock("@multica/core/paths", async () => ({ ...await vi.importActual("@multica/core/paths"), useWorkspacePaths: () => ({issueDetail: (id: string) => "/issues/" + id})}));
vi.mock("../../navigation", () => ({AppLink: ({href, children}: {href: string; children: ReactNode}) => <a href={href}>{children}</a>}));

const graph = graphSchema.parse({
  nodes: ["Design", "Frontend", "Backend", "Join", "Deploy"].map(id => ({id, title:id, description:id, assignee:null})),
  edges: [...([
    ["Design","Frontend"], ["Design","Backend"], ["Frontend","Join"], ["Backend","Join"], ["Join","Deploy"],
  ] as const).map(([source,target]) => ({id:source+target, source, target, kind:"dependency"})),
    {id:"send-back", source:"Frontend", target:"Design", kind:"feedback"},
  ],
});
function mount(oldServer=false, amendment=false) {
  const execution=workflowExecutionSchema.parse({
    state:"active", version:1, plan_hash:"hash",
    nodes:graph.nodes.map(n=>({
      node_id:n.id, issue_id:n.id+"-issue", state:"waiting", round:1,
      ...(!oldServer && {rework_restarts_round:n.id==="Join"}),
    })),
  });
  return renderWithI18n(<ReworkScope graph={graph} execution={execution} nodeId="Frontend" amendment={amendment}/>);
}

it("distinguishes a started join, an unstarted successor and an independent sibling", () => {
  mount();
  expect(screen.getByText("Work to repeat").parentElement).toHaveTextContent("Join");
  expect(screen.getByText("Waiting for the new delivery").parentElement).toHaveTextContent("Deploy");
  fireEvent.click(screen.getByText("Keep current work (2 nodes)"));
  expect(screen.getByText("Design / Backend")).toBeVisible();
  expect(screen.getByRole("link",{name:"Design"})).toHaveAttribute("href","/issues/Design-issue");
});

it("shows structural scope with an older server and no execution prediction", () => {
  mount(true);
  expect(screen.getByTestId("workflow-rework-scope")).toHaveTextContent("Join / Deploy");
  expect(screen.queryByText("Work to repeat")).toBeNull();
});

it("an amendment keeps the existing dispatch and has no restart list", () => {
  mount(false, true);
  expect(screen.getByText("Add instructions to this round and keep the current dispatch.")).toBeVisible();
  expect(screen.queryByTestId("workflow-rework-scope")).toBeNull();
});
