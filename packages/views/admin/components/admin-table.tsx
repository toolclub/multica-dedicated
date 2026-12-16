"use client";

import { useEffect, useMemo, useState, type ReactNode } from "react";
import {
  ArrowDown,
  ArrowUp,
  ChevronLeft,
  ChevronRight,
  ChevronsUpDown,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

/**
 * Sortable, paginated table for the super-admin console.
 *
 * The shared `DataTable` (packages/ui) is built for the issues grid: column
 * resizing, virtualization, sticky headers. The console lists are far smaller
 * and want the opposite trade-off — plain markup, click-to-sort, and page
 * controls — so this stays inside the admin module and depends only on the
 * base Table primitives. That keeps the add-on decoupled from upstream.
 *
 * Contract: `rows` MUST be a stable reference across renders (memoize the
 * filtered array). The page resets when `rows` or the page size changes, so a
 * fresh array on every render would reset pagination continuously.
 */
export interface AdminColumn<T> {
  id: string;
  header: string;
  cell: (row: T) => ReactNode;
  /** Provide to make the column sortable. Numbers compare numerically, the
   *  rest lexicographically with numeric collation (so "v10" > "v9"). */
  sortValue?: (row: T) => string | number;
  align?: "left" | "right";
  headClassName?: string;
  cellClassName?: string;
}

type SortDir = "asc" | "desc";
const PAGE_SIZES = [10, 25, 50, 100] as const;

export function AdminTable<T>({
  rows,
  columns,
  getRowId,
  emptyMessage,
  initialPageSize = 25,
  toolbar,
  renderRowAction,
}: {
  rows: T[];
  columns: Array<AdminColumn<T>>;
  getRowId: (row: T) => string;
  emptyMessage: string;
  initialPageSize?: number;
  /** Filter / search controls rendered above the table. */
  toolbar?: ReactNode;
  /** Trailing cell (row actions) rendered after every column. */
  renderRowAction?: (row: T) => ReactNode;
}) {
  const { t } = useT("admin");
  const [sort, setSort] = useState<{ id: string; dir: SortDir } | null>(null);
  const [pageSize, setPageSize] = useState<number>(initialPageSize);
  const [page, setPage] = useState(0);

  const sorted = useMemo(() => {
    if (!sort) return rows;
    const column = columns.find((candidate) => candidate.id === sort.id);
    const accessor = column?.sortValue;
    if (!accessor) return rows;
    const factor = sort.dir === "asc" ? 1 : -1;
    return [...rows].sort((a, b) => {
      const left = accessor(a);
      const right = accessor(b);
      if (typeof left === "number" && typeof right === "number") {
        return (left - right) * factor;
      }
      return (
        String(left).localeCompare(String(right), undefined, {
          numeric: true,
          sensitivity: "base",
        }) * factor
      );
    });
  }, [rows, columns, sort]);

  // Reset to the first page when the underlying set or page size changes —
  // otherwise a narrowed filter can leave the viewer on an out-of-range page.
  useEffect(() => {
    setPage(0);
  }, [rows, pageSize]);

  const pageCount = Math.max(1, Math.ceil(sorted.length / pageSize));
  const currentPage = Math.min(page, pageCount - 1);
  const start = currentPage * pageSize;
  const visible = sorted.slice(start, start + pageSize);
  const from = sorted.length === 0 ? 0 : start + 1;
  const to = Math.min(start + pageSize, sorted.length);

  const toggleSort = (column: AdminColumn<T>) => {
    if (!column.sortValue) return;
    setSort((previous) => {
      if (!previous || previous.id !== column.id) {
        return { id: column.id, dir: "asc" };
      }
      if (previous.dir === "asc") return { id: column.id, dir: "desc" };
      return null;
    });
  };

  return (
    <div className="flex flex-col gap-3">
      {toolbar}

      {sorted.length === 0 ? (
        <div className="flex items-center justify-center rounded-lg border border-border py-16">
          <p className="text-body text-muted-foreground">{emptyMessage}</p>
        </div>
      ) : (
        <div className="overflow-hidden rounded-lg border border-border">
          <Table>
            <TableHeader>
              <TableRow>
                {columns.map((column) => {
                  const activeDir = sort?.id === column.id ? sort.dir : null;
                  return (
                    <TableHead
                      key={column.id}
                      className={cn(
                        column.align === "right" && "text-right",
                        column.headClassName,
                      )}
                      aria-sort={
                        column.sortValue
                          ? activeDir === "asc"
                            ? "ascending"
                            : activeDir === "desc"
                              ? "descending"
                              : "none"
                          : undefined
                      }
                    >
                      {column.sortValue ? (
                        <button
                          type="button"
                          onClick={() => toggleSort(column)}
                          title={
                            activeDir === "asc"
                              ? t(($) => $.table.sort_descending)
                              : t(($) => $.table.sort_ascending)
                          }
                          className={cn(
                            "inline-flex items-center gap-1 rounded-sm text-caption font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50",
                            column.align === "right" && "flex-row-reverse",
                            activeDir && "text-foreground",
                          )}
                        >
                          {column.header}
                          {activeDir === "asc" ? (
                            <ArrowUp className="size-3" />
                          ) : activeDir === "desc" ? (
                            <ArrowDown className="size-3" />
                          ) : (
                            <ChevronsUpDown className="size-3 opacity-40" />
                          )}
                        </button>
                      ) : (
                        <span className="text-caption font-medium text-muted-foreground">
                          {column.header}
                        </span>
                      )}
                    </TableHead>
                  );
                })}
                {renderRowAction ? <TableHead className="w-px" /> : null}
              </TableRow>
            </TableHeader>
            <TableBody>
              {visible.map((row) => (
                <TableRow key={getRowId(row)}>
                  {columns.map((column) => (
                    <TableCell
                      key={column.id}
                      className={cn(
                        column.align === "right" && "text-right",
                        column.cellClassName,
                      )}
                    >
                      {column.cell(row)}
                    </TableCell>
                  ))}
                  {renderRowAction ? (
                    <TableCell className="text-right">
                      {renderRowAction(row)}
                    </TableCell>
                  ) : null}
                </TableRow>
              ))}
            </TableBody>
          </Table>

          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border px-3 py-2">
            <span className="text-caption text-muted-foreground tabular-nums">
              {t(($) => $.table.range, { from, to, total: sorted.length })}
            </span>
            <div className="flex flex-wrap items-center gap-3">
              <div className="flex items-center gap-1">
                <span className="text-caption text-muted-foreground">
                  {t(($) => $.table.page_size)}
                </span>
                {PAGE_SIZES.map((size) => (
                  <Button
                    key={size}
                    size="sm"
                    variant={size === pageSize ? "secondary" : "ghost"}
                    className="h-7 px-2 text-caption tabular-nums"
                    onClick={() => setPageSize(size)}
                  >
                    {size}
                  </Button>
                ))}
              </div>
              <div className="flex items-center gap-1">
                <Button
                  size="icon-sm"
                  variant="outline"
                  aria-label={t(($) => $.table.previous)}
                  disabled={currentPage === 0}
                  onClick={() => setPage(currentPage - 1)}
                >
                  <ChevronLeft />
                </Button>
                <span className="min-w-14 text-center text-caption tabular-nums">
                  {currentPage + 1} / {pageCount}
                </span>
                <Button
                  size="icon-sm"
                  variant="outline"
                  aria-label={t(($) => $.table.next)}
                  disabled={currentPage >= pageCount - 1}
                  onClick={() => setPage(currentPage + 1)}
                >
                  <ChevronRight />
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
