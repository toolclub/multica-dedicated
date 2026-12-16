// @vitest-environment node
import { describe, expect, it } from "vitest";
import { reusableGraph, reusableSteps } from "./reusable-template";
import {
  readRequirementTemplate,
  requirementDraftKey,
  requirementStartHref,
} from "./requirement-start";

describe("address book template reuse", () => {
  const first = {
    id: "private-node",
    title: "设计",
    description: "private worktree",
    position: { x: 0, y: 0 },
    issueId: "private-issue",
    assignee: { id: "private-user", name: "private-name", type: "member" },
    deliverable: "report",
    acceptance: "three cases",
  };
  const source = {
    description: "private scope",
    nodes: [
      first,
      { ...first, id: "b", title: "开发" },
      { ...first, id: "c", title: "检视" },
    ],
    edges: [
      { id: "e", kind: "dependency", source: "private-node", target: "b" },
      {
        id: "f",
        kind: "feedback",
        source: "c",
        target: "private-node",
        label: "branch URL",
      },
    ],
  };
  it("keeps reviewed steps, flow and human gates while dropping project and run context", () => {
    const steps = reusableSteps(source);
    steps[1]!.included = false;
    steps[0]!.title = "范围设计";
    const result = reusableGraph(source, steps, false);
    expect(
      result.nodes.map((n) => [
        n.id,
        n.title,
        n.assignee,
        n.requiresConfirmation,
      ]),
    ).toEqual([
      ["step-1", "范围设计", null, true],
      ["step-2", "检视", null, true],
    ]);
    expect(result.edges).toEqual([
      {
        id: "edge-1",
        kind: "feedback",
        source: "step-2",
        target: "step-1",
        label: undefined,
      },
    ]);
    expect(JSON.stringify(result)).not.toMatch(
      /private|report|three cases|branch URL/,
    );
    expect(source.nodes[0]).toEqual(first);
    steps[0]!.acceptance = "两种范围可验证";
    expect(reusableGraph(source, steps, true).nodes[0]!.acceptance).toBe(
      "两种范围可验证",
    );
  });
  it("separates release-specific and ordinary composers through navigation and reload", () => {
    const selected = { id: "template", revision: 3 };
    const url = new URL(
      requirementStartHref("/v8/chat", selected),
      "http://localhost",
    );
    expect(readRequirementTemplate(url.searchParams)).toEqual(selected);
    expect(requirementDraftKey(selected)).not.toEqual(
      requirementDraftKey({ ...selected, revision: 4 }),
    );
    expect(requirementDraftKey()).toBe("new-requirement");
  });
});

it("keeps a newer local intake edit when an earlier send returns", async () => {
  const {
    emptyIntake,
    updateWorkflowIntake,
    consumeWorkflowIntake,
    useWorkflowIntakeDraft,
  } = await import("./intake-draft");
  const key = "workspace:user:template:3";
  updateWorkflowIntake(key, {
    projectId: "p",
    version: "V9",
    module: "通讯录",
  });
  const sent = useWorkflowIntakeDraft.getState().draft.entries[key]!;
  updateWorkflowIntake(key, { version: "V10" });
  consumeWorkflowIntake(key, sent);
  expect(useWorkflowIntakeDraft.getState().draft.entries[key]).toEqual({
    ...sent,
    version: "V10",
  });
  const current = useWorkflowIntakeDraft.getState().draft.entries[key]!;
  consumeWorkflowIntake(key, current);
  expect(
    useWorkflowIntakeDraft.getState().draft.entries[key] ?? emptyIntake,
  ).toEqual(emptyIntake);
});
