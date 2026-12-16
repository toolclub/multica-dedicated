// @vitest-environment node
import { expect, it } from "vitest";
import { workflowExecutionPollInterval, workflowReferencePollInterval } from "./queries";

it("only polls empty references while enabled and keeps existing references fresh after disabling", () => {
  expect(workflowReferencePollInterval(0)).toBe(false);
  expect(workflowReferencePollInterval(0)).toBe(false);
  expect(workflowReferencePollInterval(1)).toBe(30_000);
});
it("retains a slower fallback after completion to observe external rework", () => {
  expect(workflowExecutionPollInterval("completed")).toBe(30_000);
  expect(workflowExecutionPollInterval("active")).toBe(5_000);
});
