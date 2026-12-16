import { fireEvent, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { WorkflowPlanPreview } from "./workflow-plan-preview";
import { WorkflowVersionDiff } from "./workflow-version-diff";

const product = {
  id: "p",
  title: "产品设计",
  description: "define",
  position: { x: 0, y: 0 },
  assignee: null,
  deliverable: "范围说明",
};
const review = {
  ...product,
  id: "r",
  title: "MR 检视",
  requiresConfirmation: true,
  deliverable: "MR !42",
  acceptance: "契约测试",
};
const g = {
  nodes: [product, review],
  edges: [
    { id: "e", source: "p", target: "r", kind: "dependency" },
    { id: "f", source: "r", target: "p", kind: "feedback", label: "补充" },
  ],
};

it("shows real initial steps, gates, owners and outputs when expanded", () => {
  renderWithI18n(<WorkflowPlanPreview graph={g} />);
  fireEvent.click(screen.getByText("Preview steps and deliverables"));
  expect(screen.getByText("First steps").nextElementSibling).toHaveTextContent(
    "产品设计",
  );
  expect(
    screen.getByText("First steps").nextElementSibling,
  ).not.toHaveTextContent("MR 检视");
  expect(
    screen.getByText("Human checkpoints").nextElementSibling,
  ).toHaveTextContent("MR 检视");
  expect(screen.getByText(/MR !42/)).toBeVisible();
  expect(screen.getByText(/契约测试/)).toBeVisible();
});

it("compares the business delta without listing canvas moves", () => {
  const changed = {
    ...g,
    nodes: [
      { ...product, position: { x: 99, y: 44 } },
      { ...review, acceptance: "加入权限用例" },
    ],
  };
  renderWithI18n(
    <WorkflowVersionDiff
      old={g}
      oldName="通讯录"
      current={changed}
      name="通讯录"
    />,
  );
  fireEvent.click(screen.getByText(/Compare with current draft/));
  expect(screen.getAllByRole("row")).toHaveLength(2);
  expect(screen.getByRole("cell", { name: "契约测试" })).toBeVisible();
  expect(screen.getByRole("cell", { name: "加入权限用例" })).toBeVisible();
});
