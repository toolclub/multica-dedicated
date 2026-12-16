import { describe, expect, it } from "vitest";
import {
  computeSharedUsageTotals,
  computeUncostedTokenTotal,
} from "./usage-totals";

describe("computeSharedUsageTotals", () => {
  it("sums only the shared segment and never folds it into cost", () => {
    const totals = computeSharedUsageTotals([
      {
        date: "2026-05-10",
        provider: "claude",
        model: "claude-sonnet-4-6",
        input_tokens: 1_000,
        output_tokens: 200,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        cost_usd_ticks: 5_000_000_000,
        task_count: 3,
        shared_task_count: 2,
        shared_input_tokens: 800,
        shared_output_tokens: 100,
        shared_cache_read_tokens: 30,
        shared_cache_write_tokens: 20,
      },
      {
        date: "2026-05-10",
        provider: "claude",
        model: "claude-opus-4-7",
        input_tokens: 500,
        output_tokens: 100,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        task_count: 1,
      },
    ]);
    expect(totals).toEqual({ taskCount: 2, tokens: 950 });
    // Usage only: no amount survives the fold, because the publisher paid.
    expect(totals).not.toHaveProperty("cost");
  });

  it("counts a run with unknown runtime attribution in no segment", () => {
    const totals = computeSharedUsageTotals([
      {
        date: "2026-05-10",
        provider: "claude",
        model: "claude-sonnet-4-6",
        input_tokens: 1_000,
        output_tokens: 200,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        task_count: 1,
      },
    ]);
    expect(totals).toEqual({ taskCount: 0, tokens: 0 });
  });
});

describe("computeUncostedTokenTotal", () => {
  it("sums the four unpriced token counters and ignores priced rows", () => {
    expect(
      computeUncostedTokenTotal([
        {
          date: "2026-05-10",
          provider: "claude",
          model: "claude-sonnet-4-6",
          input_tokens: 1_000,
          output_tokens: 200,
          cache_read_tokens: 30,
          cache_write_tokens: 20,
          task_count: 2,
          uncosted_input_tokens: 400,
          uncosted_output_tokens: 40,
          uncosted_cache_read_tokens: 3,
          uncosted_cache_write_tokens: 2,
        },
        {
          date: "2026-05-10",
          provider: "claude",
          model: "claude-opus-4-7",
          input_tokens: 500,
          output_tokens: 100,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          cost_usd_ticks: 5_000_000_000,
          task_count: 1,
        },
      ]),
    ).toBe(445);
  });

  it("returns 0 when every row is fully priced", () => {
    expect(computeUncostedTokenTotal([])).toBe(0);
    expect(
      computeUncostedTokenTotal([
        {
          date: "2026-05-10",
          provider: "claude",
          model: "claude-sonnet-4-6",
          input_tokens: 1_000,
          output_tokens: 200,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          task_count: 1,
          uncosted_input_tokens: 0,
          uncosted_output_tokens: 0,
          uncosted_cache_read_tokens: 0,
          uncosted_cache_write_tokens: 0,
        },
      ]),
    ).toBe(0);
  });
});
