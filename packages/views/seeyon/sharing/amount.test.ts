import { describe, expect, it } from "vitest";
import { costTicksToUsd } from "./amount";

describe("costTicksToUsd", () => {
  it("converts 1e-10 USD ticks to dollars", () => {
    expect(costTicksToUsd(10_000_000_000)).toBe(1);
    expect(costTicksToUsd(2_500_000_000)).toBe(0.25);
  });

  it("keeps sub-cent amounts exact enough for the summary", () => {
    expect(costTicksToUsd(1_000_000)).toBe(0.0001);
    expect(costTicksToUsd(0)).toBe(0);
  });
});
