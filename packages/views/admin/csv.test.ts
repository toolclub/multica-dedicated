import { describe, it, expect } from "vitest";
import { csvFilename, toCsv } from "./csv";

describe("toCsv", () => {
  it("joins rows with CRLF and cells with commas", () => {
    expect(toCsv([["a", "b"], ["c", "d"]])).toBe("a,b\r\nc,d");
  });

  it("quotes cells containing delimiters, quotes, or newlines", () => {
    expect(toCsv([["a,b"]])).toBe('"a,b"');
    expect(toCsv([['say "hi"']])).toBe('"say ""hi"""');
    expect(toCsv([["line1\nline2"]])).toBe('"line1\nline2"');
  });

  it("leaves plain cells untouched", () => {
    expect(toCsv([["plain", "42"]])).toBe("plain,42");
  });
});

describe("csvFilename", () => {
  it("strips path-hostile characters and spaces", () => {
    expect(csvFilename("Top agents / by run time")).toBe(
      "Top_agents_-_by_run_time.csv",
    );
  });

  it("falls back when the title is empty", () => {
    expect(csvFilename("   ")).toBe("export.csv");
  });
});
