import { describe, expect, it, vi } from "vitest";
import {
  axisUnitSuffix,
  formatYAxisValue,
  isolatedPointIndices,
  measureYAxisSize,
} from "./TimeSeriesChart";

describe("axisUnitSuffix", () => {
  it("omits empty, unitless, dimensionless 1, braced annotations, and long units", () => {
    expect(axisUnitSuffix("")).toBe("");
    expect(axisUnitSuffix("unitless")).toBe("");
    expect(axisUnitSuffix("UNITLESS")).toBe("");
    expect(axisUnitSuffix("1")).toBe("");
    expect(axisUnitSuffix("{goroutine}")).toBe("");
    expect(axisUnitSuffix("request/s")).toBe("");
  });

  it("keeps short units for compact y-axis tick labels", () => {
    expect(axisUnitSuffix("ms")).toBe("ms");
    expect(axisUnitSuffix("/s")).toBe("/s");
    expect(axisUnitSuffix("%")).toBe("%");
    expect(axisUnitSuffix("By")).toBe("By");
  });
});

describe("formatYAxisValue", () => {
  it("returns empty string for null or non-finite values", () => {
    expect(formatYAxisValue(null, "ms")).toBe("");
    expect(formatYAxisValue(Number.NaN, "ms")).toBe("");
    expect(formatYAxisValue(Number.POSITIVE_INFINITY, "/s")).toBe("");
  });

  it("never appends unitless, dimensionless 1, or long units", () => {
    expect(formatYAxisValue(0, "unitless")).toBe("0");
    expect(formatYAxisValue(0.002, "unitless")).toBe("0.002");
    expect(formatYAxisValue(10, "1")).toBe("10");
    expect(formatYAxisValue(10, "request/s")).toBe("10");
  });

  it("formats short units, compact large numbers, and small decimals cleanly", () => {
    expect(formatYAxisValue(0.002, "/s")).toBe("0.002/s");
    expect(formatYAxisValue(42.5, "ms")).toBe("42.5ms");
    expect(formatYAxisValue(15000, "By")).toBe("15KBy");
    expect(formatYAxisValue(1250000, "")).toBe("1.25M");
    expect(formatYAxisValue(0.00005, "/s")).toBe("5e-5/s");
  });
});

describe("measureYAxisSize", () => {
  it("returns at least 50px for null, empty, or short labels", () => {
    expect(measureYAxisSize(null, "11px monospace")).toBe(50);
    expect(measureYAxisSize([], "11px monospace")).toBe(50);
    expect(measureYAxisSize(["0", "1", "2"], "11px monospace")).toBe(50);
  });

  it("expands dynamically for wider labels using fallback and canvas measurement", () => {
    const labels = ["0/s", "0.0005/s", "0.0025/s"];
    expect(measureYAxisSize(labels, "11px monospace")).toBeGreaterThan(50);

    const measureText = vi.fn((text: string) => ({ width: text.length * 8 }));
    const ctx = {
      font: "",
      save: vi.fn(),
      restore: vi.fn(),
      measureText,
    } as unknown as CanvasRenderingContext2D;

    const width = measureYAxisSize(labels, "11px monospace", ctx, 23);
    expect(ctx.save).toHaveBeenCalledOnce();
    expect(ctx.restore).toHaveBeenCalledOnce();
    expect(measureText).toHaveBeenCalledWith("0.0005/s");
    expect(width).toBe(23 + "0.0005/s".length * 8);
  });
});

describe("isolatedPointIndices", () => {
  it("returns empty array for empty or continuous series", () => {
    expect(isolatedPointIndices([])).toEqual([]);
    expect(isolatedPointIndices([null, null, null])).toEqual([]);
    expect(isolatedPointIndices([1, 2, 3])).toEqual([]);
    expect(isolatedPointIndices([null, 1, 2, null])).toEqual([]);
  });

  it("detects single-element, leading, middle, trailing, and all-sparse isolated points", () => {
    expect(isolatedPointIndices([42])).toEqual([0]);
    expect(isolatedPointIndices([1, null, 2, null, 3])).toEqual([0, 2, 4]);
    expect(isolatedPointIndices([1, null, 2, 3, null, 4, null, 5, 6])).toEqual([0, 5]);
    expect(isolatedPointIndices([null, 7, null])).toEqual([1]);
  });

  it("respects zoomed sub-ranges without misclassifying edge points connected to outside neighbors", () => {
    // Index 1 is connected to index 0, index 3 is connected to index 4, index 2 is null.
    const values = [10, 20, null, 30, 40];
    expect(isolatedPointIndices(values, 1, 3)).toEqual([]);

    // Index 2 is genuinely isolated even when zooming to [1, 3].
    const sparse = [10, null, 25, null, 40];
    expect(isolatedPointIndices(sparse, 1, 3)).toEqual([2]);
  });
});
