import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen } from "@testing-library/react";
import type { Agent } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { AgentDetailInspector } from "./agent-detail-inspector";

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: () => ({ data: undefined, isSuccess: false }),
}));

// The picker is the only way agent labels ever reached the agent settings
// form. Mocking it means the assertion below fails loudly if the row is
// re-added, instead of passing because a real picker rendered nothing.
vi.mock("../../issues/components/pickers/label-picker", () => ({
  LabelPicker: () => <div data-testid="label-picker" />,
}));

vi.mock("../../common/avatar-upload-control", () => ({
  AvatarUploadControl: () => <div data-testid="avatar-upload" />,
}));

vi.mock("./inspector/model-picker", () => ({
  ModelPicker: () => <div data-testid="model-picker" />,
}));

vi.mock("./inspector/runtime-picker", () => ({
  RuntimePicker: () => <div data-testid="runtime-picker" />,
}));

vi.mock("./inspector/thinking-prop-row", () => ({
  ThinkingSettingField: () => <div data-testid="thinking-field" />,
}));

vi.mock("./inspector/service-tier-setting-field", () => ({
  ServiceTierSettingField: () => <div data-testid="service-tier-field" />,
}));

const agent = {
  id: "agent-1",
  workspace_id: "workspace-1",
  name: "Lambda",
  description: "Test agent",
  runtime_id: "runtime-1",
} as Agent;

describe("AgentDetailInspector labels", () => {
  afterEach(() => {
    cleanup();
  });

  // Agent labels were removed from the product (MUL-5600). Label Settings no
  // longer manages an agent catalog, so an attach-only picker here would be a
  // dead end pointing at a catalog the user cannot populate.
  it("does not offer a label picker", () => {
    renderWithI18n(
      <AgentDetailInspector
        agent={agent}
        runtime={null}
        runtimes={[]}
        members={[]}
        currentUserId="user-1"
        canEdit
        onUpdate={vi.fn(async () => {})}
      />,
    );

    // Sanity check: the profile card actually rendered.
    expect(screen.getByLabelText("Name")).toBeInTheDocument();
    expect(screen.queryByText("Directory limit")).toBeNull();

    expect(screen.queryByTestId("label-picker")).toBeNull();
    expect(screen.queryByText("Labels")).toBeNull();
  });

  it("shows the Chinese bound workdir label to the owner", () => {
    renderWithI18n(
      <AgentDetailInspector
        agent={{ ...agent, owner_id: "user-1" }}
        runtime={null}
        runtimes={[]}
        members={[]}
        currentUserId="user-1"
        canEdit
        onUpdate={vi.fn(async () => {})}
      />,
      { locale: "zh-Hans" },
    );

    expect(screen.getByText("绑定工作目录")).toBeInTheDocument();
    expect(screen.queryByText("限定目录")).toBeNull();
  });

  it("only lets the owner clear a previously configured directory limit", () => {
    const owned = { ...agent, owner_id: "user-1", confined_workdir: "/work/old" } as Agent;
    const onUpdate = vi.fn(async () => {});
    const { rerender } = renderWithI18n(
      <AgentDetailInspector
        agent={owned}
        runtime={null}
        runtimes={[]}
        members={[]}
        currentUserId="user-1"
        canEdit
        onUpdate={onUpdate}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Remove directory limit" }));
    expect(onUpdate).toHaveBeenCalledWith(agent.id, { confined_workdir: "" });

    rerender(
      <AgentDetailInspector
        agent={owned}
        runtime={null}
        runtimes={[]}
        members={[]}
        currentUserId="user-2"
        canEdit
        onUpdate={onUpdate}
      />,
    );
    expect(screen.getByText("Bound working directory")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remove directory limit" })).toBeNull();
  });
});
