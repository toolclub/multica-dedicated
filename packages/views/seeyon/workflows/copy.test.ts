// @vitest-environment node
import { expect, it } from "vitest";
import english from "../../locales/en/workflowOrchestration.json";
import { problemText } from "./copy";

it("prioritizes stable problem codes over coarse fields and falls back for older responses",()=>{
  expect(problemText("nodes",english.editor,"dependency_cycle")).toBe(english.editor.cycle);
  expect(problemText("nodes",english.editor,"workflow_invalid_issue")).toBe(english.editor.invalidIssue);
  expect(problemText("title",english.editor,"future_code")).toBe(english.editor.requiredTitle);
  expect(problemText("description",english.editor)).toBe(english.editor.requiredDescription);
});

it("distinguishes an inaccessible selected assignee from an empty required selection",()=>{
  expect(problemText("assignee",english.editor,"assignee_unavailable")).toBe(english.editor.missingActor);
  expect(problemText("assignee",english.editor,"assignee_required")).toBe(english.editor.requiredAssignee);
  expect(problemText("description",english.editor,"node_content_limit")).toBe(english.editor.nodeContentLimit);
  expect(problemText("graph",english.editor,"graph_limit")).toBe(english.editor.graphLimit);
});
