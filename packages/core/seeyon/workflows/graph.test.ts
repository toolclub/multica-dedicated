// @vitest-environment node
import { describe, expect, it } from "vitest";
import { validateGraph, layoutGraph, restorePlanGraph } from "./graph";
import type { WorkflowGraph } from "./schema";
const node = (id: string) => ({
  id,
  title: id,
  description: "Do the work",
  assignee: { type: "member", id: "person" },
  position: { x: 0, y: 0 },
});
const graph = (): WorkflowGraph => ({
  nodes: [node("design"), node("build"), node("test")],
  edges: [
    { id: "a", source: "design", target: "build", kind: "dependency" },
    { id: "b", source: "build", target: "test", kind: "dependency" },
  ],
});
describe("reference graph validation", () => {
  it("allows unassigned template roles while keeping reference and content validation", () => {
    const g = graph();
    g.nodes = g.nodes.map((n) => ({ ...n, assignee: null }));
    expect(validateGraph(g, { requireAssignee: false })).toEqual([]);
    expect(validateGraph(g)).toEqual(g.nodes.map((n) => ({ nodeId: n.id, field: "assignee" })));
    g.nodes[0]!.description = "";
    expect(validateGraph(g, { requireAssignee: false })).toEqual([{ nodeId: "design", field: "description" }]);
  });
  it.each([
    { type: "member", id: "" },
    { type: "unknown", id: "person" },
  ])("rejects malformed assignees even in a template: %j", (assignee) => {
    const g = graph();
    g.nodes = g.nodes.map((n) => ({ ...n, assignee: null }));
    g.nodes[0]!.assignee = assignee;
    expect(validateGraph(g, { requireAssignee: false })).toEqual([
      { nodeId: "design", field: "assignee" },
    ]);
  });
  it("identifies required fields by stable node id", () => {
    const g = graph();
    g.nodes[1] = {
      ...g.nodes[1]!,
      title: " ",
      description: "",
      assignee: null,
    };
    expect(validateGraph(g)).toEqual([
      { nodeId: "build", field: "title" },
      { nodeId: "build", field: "description" },
      { nodeId: "build", field: "assignee" },
    ]);
  });
  it("allows labelled rework without treating it as an executable dependency cycle", () => {
    const g = graph();
    g.edges.push({
      id: "rework",
      source: "test",
      target: "build",
      kind: "feedback",
      label: "Product defect",
    });
    expect(validateGraph(g)).toEqual([]);
    g.edges[2]!.kind = "dependency";
    expect(validateGraph(g)).toContainEqual({ field: "cycle" });
  });
  it("requires feedback conditions and catches dangling edges", () => {
    const g = graph();
    g.edges.push({ id: "c", source: "test", target: "gone", kind: "feedback" });
    expect(validateGraph(g)).toContainEqual({ nodeId: "test", field: "edge" });
    expect(validateGraph(g)).toContainEqual({
      nodeId: "test",
      field: "feedback",
    });
  });
  it("rejects an empty graph", () =>
    expect(validateGraph({ nodes: [], edges: [] })).toEqual([
      { field: "nodes" },
    ]));
  it("lays out dependencies without changing identity, assignees or feedback", () => {
    const g = graph();
    g.edges.push({
      id: "c",
      source: "test",
      target: "build",
      kind: "feedback",
      label: "Defect",
    });
    const result = layoutGraph(g);
    expect(result.nodes[0]!.position.x).toBeLessThan(
      result.nodes[1]!.position.x,
    );
    expect(result.nodes[1]!.position.x).toBeLessThan(
      result.nodes[2]!.position.x,
    );
    expect(result.edges).toEqual(g.edges);
    expect(result.nodes.map((n) => n.id)).toEqual(g.nodes.map((n) => n.id));
    expect(g.nodes[1]!.position.x).toBe(0);
  });
});


it("restores dependencies and feedback without rewinding current Issue links", () => {
  const historical = graph();
  historical.nodes[0] = { ...historical.nodes[0]!, issueId: "old" };
  historical.edges.push({ id: "rework", source: "test", target: "design", kind: "feedback", label: "Rejected" });
  const current = graph();
  current.nodes[0] = { ...current.nodes[0]!, issueId: "latest" };
  const restored = restorePlanGraph(historical, current);
  expect(restored.nodes[0]?.issueId).toBe("latest");
  expect(restored.edges).toEqual(historical.edges);
  expect(historical.nodes[0]?.issueId).toBe("old");
});
