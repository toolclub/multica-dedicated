// @vitest-environment jsdom

import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import type { AgentCopySkillSource } from "@multica/core/seeyon/sharedskillcopy";
import { renderWithI18n } from "../../test/i18n";

const mocks = vi.hoisted(() => ({
  workspaceSkills: [] as { id: string; name: string }[],
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({
    data: mocks.workspaceSkills,
    isLoading: false,
    error: null,
  }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/workspace/queries", () => ({
  skillListOptions: () => ({ queryKey: ["skills"] }),
}));

import { AgentCopySkillEntries } from "./agent-copy-skill-entries";

const FOREIGN_SKILLS: AgentCopySkillSource[] = [
  {
    id: "skill-review",
    name: "Review",
    workspaceId: "ws-src",
    sameNameAsTarget: false,
  },
  {
    id: "skill-release",
    name: "Release",
    workspaceId: "ws-src",
    sameNameAsTarget: true,
  },
];

function Harness({ onChange }: { onChange?: (next: Set<string>) => void }) {
  const [selectedIds, setSelectedIds] = useState(
    new Set(["skill-review", "skill-release"]),
  );
  return (
    <AgentCopySkillEntries
      foreignSkills={FOREIGN_SKILLS}
      selectedIds={selectedIds}
      onChange={(next) => {
        setSelectedIds(next);
        onChange?.(next);
      }}
    />
  );
}

beforeEach(() => {
  mocks.workspaceSkills = [];
});

describe("AgentCopySkillEntries", () => {
  it("shows every source skill as a copy candidate", () => {
    renderWithI18n(<Harness />);

    expect(screen.getAllByTestId("agent-copy-skill-entry")).toHaveLength(2);
    const labels = screen.getAllByTestId("agent-copy-skill-copy-label");
    expect(labels.map((label) => label.textContent)).toEqual([
      "Will be copied to this workspace",
      "Will be copied to this workspace",
    ]);
    expect(screen.getAllByTestId("agent-copy-skill-toggle")[0]!).toBeChecked();
  });

  it("previews a rename only for a name the workspace already uses", () => {
    // The live skill list has "Release", so the source skill of that name gets
    // the preview; "Review" is absent and stays without one.
    mocks.workspaceSkills = [{ id: "local-release", name: "Release" }];
    renderWithI18n(<Harness />);

    expect(screen.getAllByTestId("agent-copy-skill-rename-preview")).toHaveLength(
      1,
    );
    expect(
      screen.getAllByTestId("agent-copy-skill-entry")[1],
    ).toHaveTextContent(
      "A skill with this name already exists here, so the copy will be renamed",
    );
  });

  it("ignores a stale seeded flag once the live list is loaded", () => {
    // The draft was seeded when "Release" existed; it has since been renamed or
    // deleted. The loaded list is authoritative, so no preview may remain.
    mocks.workspaceSkills = [];
    renderWithI18n(<Harness />);

    expect(screen.queryAllByTestId("agent-copy-skill-rename-preview")).toHaveLength(
      0,
    );
  });

  it("removes an unchecked skill from the submitted selection", () => {
    const onChange = vi.fn();
    renderWithI18n(<Harness onChange={onChange} />);

    fireEvent.click(screen.getAllByTestId("agent-copy-skill-toggle")[0]!);

    expect(onChange).toHaveBeenCalledTimes(1);
    expect(onChange.mock.calls[0]?.[0]).toEqual(new Set(["skill-release"]));
    expect(screen.getAllByTestId("agent-copy-skill-toggle")[0]!).not.toBeChecked();
  });

  it("renders nothing when the duplicate carries no foreign skill", () => {
    renderWithI18n(
      <AgentCopySkillEntries
        foreignSkills={[]}
        selectedIds={new Set()}
        onChange={() => {}}
      />,
    );

    expect(screen.queryByTestId("agent-copy-skills")).toBeNull();
  });
});
