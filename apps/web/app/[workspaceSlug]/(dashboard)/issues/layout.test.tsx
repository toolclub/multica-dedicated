import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import IssuesLayout from "./layout";
import IssueDetailPage from "./[id]/page";

const params = vi.hoisted(() => ({ id: "", name: "" }));
vi.mock("next/navigation", () => ({ useParams: () => params }));
vi.mock("@multica/views/issues/components", () => ({
  IssueDetailRoute: ({ routeId }: { routeId: string }) => {
    if (routeId === "broken") throw new Error("Issue failed to render");
    return <input aria-label={routeId} />;
  },
}));

function detail(id: string) {
  Object.assign(params, { id, name: undefined });
  return <IssuesLayout><IssueDetailPage key={id} /></IssuesLayout>;
}

describe("IssuesLayout", () => {
  it("keeps an in-progress edit while Next replaces the UUID page segment", () => {
    const id = "cb240efb-154c-42a8-ae92-42b02676feca";
    const { rerender } = render(detail(id));
    const input = screen.getByLabelText(id);
    fireEvent.change(input, { target: { value: "unfinished edit" } });
    rerender(detail("MUL-12"));
    expect(screen.getByLabelText("MUL-12")).toBe(input);
    expect(input).toHaveValue("unfinished edit");
  });

  it("leaves the list and deliverable routes to their pages", () => {
    Object.assign(params, { id: undefined, name: undefined });
    const { rerender } = render(<IssuesLayout>Board</IssuesLayout>);
    expect(screen.getByText("Board")).toBeVisible();
    expect(screen.queryByRole("textbox")).toBeNull();
    Object.assign(params, { id: "MUL-12", name: "report.html" });
    rerender(<IssuesLayout>Report</IssuesLayout>);
    expect(screen.getByText("Report")).toBeVisible();
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("recovers the error boundary when navigating to a different issue", () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      const { rerender } = render(detail("broken"));
      expect(screen.getByRole("alert")).toHaveTextContent("Issue failed to render");
      rerender(detail("MUL-13"));
      expect(screen.getByLabelText("MUL-13")).toBeVisible();
    } finally {
      error.mockRestore();
    }
  });
});
