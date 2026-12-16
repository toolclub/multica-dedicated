// @vitest-environment jsdom

import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import type { AgentCopySkillSource } from "@multica/core/seeyon/sharedskillcopy";
import type { SkillSummary } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

const mocks = vi.hoisted(() => ({
  workspaceSkills: [] as SkillSummary[],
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

import { AgentCopySkillSection } from "./agent-copy-skill-section";

const localSkill = (id: string, name: string): SkillSummary => ({
  id,
  workspace_id: "ws-1",
  name,
  description: "",
  config: {},
  created_by: "user-1",
  created_at: "2026-10-16T00:00:00Z",
  updated_at: "2026-10-16T00:00:00Z",
});

const FOREIGN_SKILLS: AgentCopySkillSource[] = [
  {
    id: "foreign-1",
    name: "Foreign skill",
    workspaceId: "ws-src",
    sameNameAsTarget: false,
  },
];

function Harness({
  initial = ["local-1", "foreign-1"],
  onChange,
}: {
  initial?: string[];
  onChange?: (next: Set<string>) => void;
}) {
  const [skillIds, setSkillIds] = useState(new Set(initial));
  return (
    <AgentCopySkillSection
      skillIds={skillIds}
      foreignSkills={FOREIGN_SKILLS}
      onChange={(next) => {
        setSkillIds(next);
        onChange?.(next);
      }}
    />
  );
}

beforeEach(() => {
  mocks.workspaceSkills = [localSkill("local-1", "Local skill")];
});

describe("AgentCopySkillSection", () => {
  it("counts only local skills in the picker when a copy is selected", () => {
    renderWithI18n(<Harness />);

    // One local skill selected, one foreign copy listed separately: the picker
    // must not show "2 selected" for a selection it cannot toggle.
    expect(screen.getByText("(1)")).toBeInTheDocument();
    expect(screen.getAllByTestId("agent-copy-skill-entry")).toHaveLength(1);
    expect(screen.getByText("Foreign skill")).toBeInTheDocument();
  });

  it("keeps the picker closed on a foreign-only selection", () => {
    renderWithI18n(<Harness initial={["foreign-1"]} />);

    // A selection the picker does not own must not expand it or add a count.
    expect(screen.queryByText("(1)")).toBeNull();
    expect(
      screen.getByText("Add skills from workspace"),
    ).toBeInTheDocument();
    expect(screen.getAllByTestId("agent-copy-skill-toggle")[0]!).toBeChecked();
  });

  it("leaves the picker count alone when a copy is unchecked", () => {
    renderWithI18n(<Harness />);

    fireEvent.click(screen.getAllByTestId("agent-copy-skill-toggle")[0]!);

    expect(screen.getByText("(1)")).toBeInTheDocument();
    expect(screen.getAllByTestId("agent-copy-skill-toggle")[0]!).not.toBeChecked();
  });

  it("preserves the selected copies when the local picker changes", () => {
    const onChange = vi.fn();
    renderWithI18n(<Harness onChange={onChange} />);

    fireEvent.click(screen.getByRole("button", { name: /Local skill/ }));

    expect(onChange).toHaveBeenCalledTimes(1);
    expect(onChange.mock.calls[0]?.[0]).toEqual(new Set(["foreign-1"]));
    expect(screen.getAllByTestId("agent-copy-skill-toggle")[0]!).toBeChecked();
  });
});
