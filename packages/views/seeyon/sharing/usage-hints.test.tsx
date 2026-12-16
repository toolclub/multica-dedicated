import { describe, expect, it } from "vitest";
import { screen } from "@testing-library/react";
import type { DashboardUsageDaily } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { UsageCostHints } from "./usage-hints";

function row(overrides: Partial<DashboardUsageDaily> = {}): DashboardUsageDaily {
  return {
    date: "2026-10-17",
    provider: "anthropic",
    model: "claude-sonnet-4-6",
    input_tokens: 1_000,
    output_tokens: 2_000,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    task_count: 2,
    ...overrides,
  };
}

const unattributed = {
  task_count: 3,
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
};

describe("UsageCostHints", () => {
  it("renders the shared badge, estimate marker and unknown-attribution notice", () => {
    renderWithI18n(
      <UsageCostHints
        usage={[
          row({
            shared_task_count: 4,
            shared_input_tokens: 3_000,
            shared_output_tokens: 1_500,
            shared_cache_read_tokens: 400,
            shared_cache_write_tokens: 100,
            uncosted_input_tokens: 0,
            uncosted_output_tokens: 2_000,
            uncosted_cache_read_tokens: 0,
            uncosted_cache_write_tokens: 0,
          }),
        ]}
        unattributed={unattributed}
      />,
    );

    const shared = screen.getByTestId("usage-shared-badge");
    // Usage only: runs and tokens, never money (COST-2).
    expect(shared.textContent).toContain("about 4 runs");
    expect(shared.textContent).toContain("5K");
    expect(shared.textContent).not.toContain("$");

    expect(screen.getByTestId("usage-estimate-hint").textContent).toContain(
      "Cost includes estimated amounts",
    );
    const unknown = screen.getByTestId("usage-unattributed-hint");
    expect(unknown.textContent).toContain("3 runs have unknown attribution");
    expect(unknown.textContent).not.toContain("$");
  });

  it("renders nothing when there is no shared, unpriced or unattributed usage", () => {
    renderWithI18n(<UsageCostHints usage={[row()]} unattributed={undefined} />);

    expect(screen.queryByTestId("usage-shared-badge")).not.toBeInTheDocument();
    expect(screen.queryByTestId("usage-estimate-hint")).not.toBeInTheDocument();
    expect(
      screen.queryByTestId("usage-unattributed-hint"),
    ).not.toBeInTheDocument();
  });

  it("hides the unknown-attribution notice when its count is zero", () => {
    renderWithI18n(
      <UsageCostHints
        usage={[]}
        unattributed={{ ...unattributed, task_count: 0 }}
      />,
    );

    expect(
      screen.queryByTestId("usage-unattributed-hint"),
    ).not.toBeInTheDocument();
  });
});
