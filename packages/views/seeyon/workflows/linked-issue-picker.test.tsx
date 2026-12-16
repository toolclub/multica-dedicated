import "../../test/workflow-i18n";
import { expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
const children = vi.hoisted(() => vi.fn(async () => ({ issues: [
  { id: "available", identifier: "W-2", title: "Available child" },
  { id: "linked", identifier: "W-3", title: "Already linked" },
] })));
vi.mock("@multica/core/api", async () => ({
  ...(await vi.importActual("@multica/core/api")), api: { listChildIssues: children },
}));
vi.mock("./linked-issue-summary", () => ({ LinkedIssueSummary: () => <div>Automatically dispatched issue</div> }));
import { LinkedIssuePicker } from "./linked-issue-picker";
it("keeps repair secondary and limits choices to unlinked children of the parent", async () => {
  const changed = vi.fn();
  render(<QueryClientProvider client={new QueryClient()}>
    <LinkedIssuePicker wsId="ws" parentIssueId="parent" linkedIssueIds={["linked"]} onChange={changed} disabled={false} />
  </QueryClientProvider>);
  expect(screen.getByText("Automatically dispatched issue")).toBeInTheDocument();
  const repair = screen.getByRole("button", { name: "Link an issue" });
  expect(repair.closest("details")).not.toHaveAttribute("open");
  fireEvent.click(screen.getByText("Correct issue link"));
  fireEvent.click(repair);
  const choice = await screen.findByRole("button", { name: /Available child/ });
  expect(children).toHaveBeenCalledWith("parent");
  expect(screen.queryByText("Already linked")).not.toBeInTheDocument();
  fireEvent.click(choice);
  expect(changed).toHaveBeenCalledWith("available");
});
it("explains why unbound references cannot be manually linked", () => {
  render(<QueryClientProvider client={new QueryClient()}><LinkedIssuePicker wsId="ws" onChange={vi.fn()} disabled={false} /></QueryClientProvider>);
  fireEvent.click(screen.getByText("Correct issue link"));
  expect(screen.getByRole("button", { name: "Link an issue" })).toBeDisabled();
  expect(screen.getByText(/after Mika creates the parent issue/)).toBeInTheDocument();
});
