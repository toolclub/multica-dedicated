import { describe, it, expect } from "vitest";
import {
  formatAdminCompact,
  formatAdminDateTime,
  formatAdminDuration,
  formatAdminDurationAxis,
  formatAdminPercent,
  formatAdminUsdFromTicks,
} from "./format";

describe("formatAdminDateTime", () => {
  it("renders an em dash for missing or empty timestamps", () => {
    expect(formatAdminDateTime(null)).toBe("—");
    expect(formatAdminDateTime(undefined)).toBe("—");
    expect(formatAdminDateTime("")).toBe("—");
  });

  it("renders an em dash for an unparseable timestamp instead of 'Invalid Date'", () => {
    expect(formatAdminDateTime("not-a-date")).toBe("—");
  });

  it("formats a valid RFC3339 timestamp", () => {
    const out = formatAdminDateTime("2026-01-02T03:04:00Z");
    expect(out).not.toBe("—");
    expect(out).toContain("2026");
  });
});

describe("formatAdminUsdFromTicks", () => {
  it("scales ticks (1e-10 USD) by magnitude", () => {
    expect(formatAdminUsdFromTicks(0)).toBe("$0.00");
    expect(formatAdminUsdFromTicks(1e10)).toBe("$1.00");
    expect(formatAdminUsdFromTicks(100e10)).toBe("$100.00");
    expect(formatAdminUsdFromTicks(1_000_000e10)).toBe("$1,000,000");
  });

  it("keeps sub-cent spend visible rather than rounding to zero", () => {
    expect(formatAdminUsdFromTicks(1e6)).toBe("$0.0001");
  });
});

describe("formatAdminDuration", () => {
  it("renders empty and sub-minute as 0m", () => {
    expect(formatAdminDuration(0)).toBe("0m");
    expect(formatAdminDuration(-5)).toBe("0m");
    expect(formatAdminDuration(30)).toBe("0m");
  });

  it("scales minutes -> hours -> days", () => {
    expect(formatAdminDuration(90)).toBe("1m");
    expect(formatAdminDuration(3700)).toBe("1h 1m");
    expect(formatAdminDuration(90000)).toBe("1d 1h");
  });
});

describe("formatAdminDurationAxis", () => {
  it("picks a single unit so the axis stays narrow", () => {
    expect(formatAdminDurationAxis(0)).toBe("0");
    expect(formatAdminDurationAxis(30)).toBe("1m");
    expect(formatAdminDurationAxis(3599)).toBe("60m");
    expect(formatAdminDurationAxis(3600)).toBe("1h");
    expect(formatAdminDurationAxis(5400)).toBe("2h");
    expect(formatAdminDurationAxis(86400)).toBe("1d");
    expect(formatAdminDurationAxis(172800)).toBe("2d");
  });
});

describe("formatAdminPercent", () => {
  it("renders zero, ratios, and non-finite input safely", () => {
    expect(formatAdminPercent(0)).toBe("0%");
    expect(formatAdminPercent(0.1234)).toBe("12.3%");
    expect(formatAdminPercent(Number.NaN)).toBe("0%");
  });
});

describe("formatAdminCompact", () => {
  it("leaves small integers untouched and compacts large ones", () => {
    expect(formatAdminCompact(0)).toBe("0");
    expect(formatAdminCompact(42)).toBe("42");
    expect(formatAdminCompact(1500)).toMatch(/1\.5\s*K/i);
  });
});
