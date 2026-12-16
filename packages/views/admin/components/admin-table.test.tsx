// @vitest-environment jsdom

import { describe, expect, it } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithI18n } from "../../test/i18n";
import { AdminTable, type AdminColumn } from "./admin-table";

interface Row {
  id: string;
  name: string;
  count: number;
}

const columns: Array<AdminColumn<Row>> = [
  { id: "name", header: "Name", sortValue: (row) => row.name, cell: (row) => row.name },
  {
    id: "count",
    header: "Count",
    align: "right",
    sortValue: (row) => row.count,
    cell: (row) => String(row.count),
  },
];

const threeRows: Row[] = [
  { id: "a", name: "Bravo", count: 2 },
  { id: "b", name: "Alpha", count: 3 },
  { id: "c", name: "Charlie", count: 1 },
];

const manyRows: Row[] = Array.from({ length: 30 }, (_, index) => ({
  id: `row-${index}`,
  name: `Item ${String(index).padStart(2, "0")}`,
  count: index,
}));

function renderTable(rows: Row[], initialPageSize?: number) {
  return renderWithI18n(
    <AdminTable
      rows={rows}
      columns={columns}
      getRowId={(row) => row.id}
      emptyMessage="Nothing here"
      initialPageSize={initialPageSize}
    />,
  );
}

function visibleNames(container: HTMLElement): string[] {
  return Array.from(container.querySelectorAll("tbody tr")).map(
    (row) => row.querySelector("td")?.textContent ?? "",
  );
}

describe("AdminTable", () => {
  it("renders every row and the range summary", () => {
    const { container } = renderTable(threeRows);
    expect(visibleNames(container)).toEqual(["Bravo", "Alpha", "Charlie"]);
    expect(screen.getByText("1–3 of 3")).toBeTruthy();
  });

  it("shows the empty message instead of a table when there are no rows", () => {
    const { container } = renderTable([]);
    expect(screen.getByText("Nothing here")).toBeTruthy();
    expect(container.querySelector("tbody")).toBeNull();
  });

  it("cycles a column through ascending, descending, then unsorted", async () => {
    const user = userEvent.setup();
    const { container } = renderTable(threeRows);
    const nameHeader = screen.getByRole("button", { name: /name/i });

    await user.click(nameHeader);
    expect(visibleNames(container)).toEqual(["Alpha", "Bravo", "Charlie"]);
    expect(
      container.querySelector('th[aria-sort="ascending"]'),
    ).not.toBeNull();

    await user.click(nameHeader);
    expect(visibleNames(container)).toEqual(["Charlie", "Bravo", "Alpha"]);
    expect(
      container.querySelector('th[aria-sort="descending"]'),
    ).not.toBeNull();

    await user.click(nameHeader);
    expect(visibleNames(container)).toEqual(["Bravo", "Alpha", "Charlie"]);
    expect(container.querySelector('th[aria-sort="ascending"]')).toBeNull();
  });

  it("sorts numerically for numeric sort values", async () => {
    const user = userEvent.setup();
    const { container } = renderTable(threeRows);
    await user.click(screen.getByRole("button", { name: /count/i }));
    expect(visibleNames(container)).toEqual(["Charlie", "Bravo", "Alpha"]);
  });

  it("paginates and advances through pages", async () => {
    const user = userEvent.setup();
    const { container } = renderTable(manyRows);
    expect(container.querySelectorAll("tbody tr")).toHaveLength(25);
    expect(screen.getByText("1–25 of 30")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: /next page/i }));
    expect(container.querySelectorAll("tbody tr")).toHaveLength(5);
    expect(screen.getByText("26–30 of 30")).toBeTruthy();
    expect(
      (screen.getByRole("button", { name: /next page/i }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });

  it("resets to the first page when the page size changes", async () => {
    const user = userEvent.setup();
    const { container } = renderTable(manyRows);

    await user.click(screen.getByRole("button", { name: /next page/i }));
    expect(screen.getByText("26–30 of 30")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "10" }));
    expect(container.querySelectorAll("tbody tr")).toHaveLength(10);
    expect(screen.getByText("1–10 of 30")).toBeTruthy();
  });

  it("clamps to the last valid page when the row set shrinks", async () => {
    const user = userEvent.setup();
    const { rerender, container } = renderWithI18n(
      <AdminTable
        rows={manyRows}
        columns={columns}
        getRowId={(row) => row.id}
        emptyMessage="Nothing here"
      />,
    );
    await user.click(screen.getByRole("button", { name: /next page/i }));
    expect(screen.getByText("26–30 of 30")).toBeTruthy();

    rerender(
      <AdminTable
        rows={threeRows}
        columns={columns}
        getRowId={(row) => row.id}
        emptyMessage="Nothing here"
      />,
    );
    expect(screen.getByText("1–3 of 3")).toBeTruthy();
    expect(visibleNames(container)).toEqual(["Bravo", "Alpha", "Charlie"]);
  });
});
