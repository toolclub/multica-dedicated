/**
 * Minimal CSV serialisation for the admin console's export buttons. Values are
 * quoted only when they contain a delimiter, quote, or newline, and a UTF-8 BOM
 * is prepended on download so Excel opens non-ASCII cells correctly.
 */
export function toCsv(rows: string[][]): string {
  return rows.map((row) => row.map(escapeCsvCell).join(",")).join("\r\n");
}

function escapeCsvCell(value: string): string {
  if (/[",\r\n]/.test(value)) {
    return `"${value.replace(/"/g, '""')}"`;
  }
  return value;
}

/** Turn a human title into a safe download filename stem. */
export function csvFilename(title: string, fallback = "export"): string {
  const stem = title
    .trim()
    .replace(/[\\/:*?"<>|]+/g, "-")
    .replace(/\s+/g, "_")
    .slice(0, 80);
  return `${stem || fallback}.csv`;
}

/** Trigger a client-side CSV download. Browser-only (no-op on the server). */
export function downloadCsv(title: string, rows: string[][]): void {
  if (typeof document === "undefined") return;
  const blob = new Blob([`\uFEFF${toCsv(rows)}`], {
    type: "text/csv;charset=utf-8;",
  });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = csvFilename(title);
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  URL.revokeObjectURL(url);
}
