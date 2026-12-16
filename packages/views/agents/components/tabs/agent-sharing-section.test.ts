// @vitest-environment node
import { describe, expect, it } from "vitest";

import { filterWorkspaceCandidates } from "./agent-sharing-section";

const candidates = [
  { id: "ws-1", name: "OA AI Native Demo" },
  { id: "ws-2", name: "智能应用开发部" },
  { id: "ws-3", name: "AI Platform" },
];

// The workspace picker is a searchable combobox; its behaviour that matters is
// the filter: name substring (case-insensitive) plus pinyin, so both English
// and Chinese workspace names can be found as you type.
describe("filterWorkspaceCandidates", () => {
  it("returns everything when the query is empty or blank", () => {
    expect(filterWorkspaceCandidates(candidates, "")).toEqual(candidates);
    expect(filterWorkspaceCandidates(candidates, "   ")).toEqual(candidates);
  });

  it("matches by case-insensitive substring", () => {
    expect(filterWorkspaceCandidates(candidates, "platform")).toEqual([
      { id: "ws-3", name: "AI Platform" },
    ]);
    expect(filterWorkspaceCandidates(candidates, "oa ai")).toEqual([
      { id: "ws-1", name: "OA AI Native Demo" },
    ]);
  });

  it("matches Chinese names by pinyin (prefix) and initials", () => {
    expect(filterWorkspaceCandidates(candidates, "zhineng")).toEqual([
      { id: "ws-2", name: "智能应用开发部" },
    ]);
    // Initial-letter abbreviation: znyy = ZhiNeng YingYong KaiFa Bu.
    expect(filterWorkspaceCandidates(candidates, "znyy")).toEqual([
      { id: "ws-2", name: "智能应用开发部" },
    ]);
  });

  it("matches Chinese names in their own script", () => {
    expect(filterWorkspaceCandidates(candidates, "智能")).toEqual([
      { id: "ws-2", name: "智能应用开发部" },
    ]);
  });

  it("returns nothing for a query that matches no workspace", () => {
    expect(filterWorkspaceCandidates(candidates, "zzz-no-match")).toEqual([]);
  });
});
