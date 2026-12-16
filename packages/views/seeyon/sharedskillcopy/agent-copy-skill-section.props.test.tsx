// @vitest-environment jsdom

// Direct prop-level guard for the M6 split: the picker must never receive a
// cross-workspace id, and the handler it is given must merge the local result
// with the copies the user still has selected.
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { act } from "@testing-library/react";
import type { AgentCopySkillSource } from "@multica/core/seeyon/sharedskillcopy";
import { renderWithI18n } from "../../test/i18n";

const picker = vi.hoisted(() => ({
  selectedIds: null as ReadonlySet<string> | null,
  onChange: null as ((next: Set<string>) => void) | null,
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: [], isLoading: false, error: null }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/workspace/queries", () => ({
  skillListOptions: () => ({ queryKey: ["skills"] }),
}));

vi.mock("../../agents/components/skill-multi-select", () => ({
  SkillMultiSelect: (props: {
    selectedIds: ReadonlySet<string>;
    onChange: (ids: Set<string>) => void;
  }) => {
    picker.selectedIds = props.selectedIds;
    picker.onChange = props.onChange;
    return <div data-testid="local-picker" />;
  },
}));

import { AgentCopySkillSection } from "./agent-copy-skill-section";

const FOREIGN: AgentCopySkillSource[] = [
  {
    id: "foreign-1",
    name: "Foreign skill",
    workspaceId: "ws-src",
    sameNameAsTarget: false,
  },
];

function Harness({ onChange }: { onChange: (next: Set<string>) => void }) {
  const [skillIds, setSkillIds] = useState(
    new Set(["local-1", "local-2", "foreign-1"]),
  );
  return (
    <AgentCopySkillSection
      skillIds={skillIds}
      foreignSkills={FOREIGN}
      onChange={(next) => {
        setSkillIds(next);
        onChange(next);
      }}
    />
  );
}

describe("AgentCopySkillSection picker props", () => {
  it("only gives the picker local ids and merges the chosen copies back", () => {
    const onChange = vi.fn();
    renderWithI18n(<Harness onChange={onChange} />);

    expect(picker.selectedIds).not.toBeNull();
    expect([...picker.selectedIds!].sort()).toEqual(["local-1", "local-2"]);
    expect(picker.selectedIds!.has("foreign-1")).toBe(false);

    act(() => {
      picker.onChange!(new Set(["local-2"]));
    });

    expect(onChange).toHaveBeenLastCalledWith(
      new Set(["local-2", "foreign-1"]),
    );
  });
});
