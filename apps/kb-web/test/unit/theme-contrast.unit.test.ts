import { describe, expect, it } from "vitest";
import { contrastRatio, relativeLuminance } from "../../src/ui/contrast";
import { CONTRAST_PAIRS, palettes } from "../../src/ui/palette";

describe("contrast maths", () => {
  it("matches the WCAG reference values", () => {
    expect(relativeLuminance("#000000")).toBe(0);
    expect(relativeLuminance("#ffffff")).toBe(1);
    expect(contrastRatio("#000000", "#ffffff")).toBeCloseTo(21, 5);
    expect(contrastRatio("#777777", "#ffffff")).toBeCloseTo(4.48, 1);
  });

  it("is symmetric and accepts shorthand hex", () => {
    expect(contrastRatio("#fff", "#000")).toBeCloseTo(contrastRatio("#000", "#fff"), 10);
  });

  it("rejects colours that are not hex", () => {
    expect(() => relativeLuminance("rgba(0,0,0,1)")).toThrow("not a hex colour");
  });
});

describe("theme tokens meet WCAG AA", () => {
  for (const [name, palette] of Object.entries(palettes)) {
    describe(`${name} palette`, () => {
      for (const pair of CONTRAST_PAIRS) {
        it(`${pair.fg} on ${pair.bg} >= ${String(pair.min)}:1`, () => {
          const fg = palette[pair.fg];
          const bg = palette[pair.bg];
          expect(contrastRatio(fg, bg)).toBeGreaterThanOrEqual(pair.min);
        });
      }
    });
  }

  it("checks text pairs at 4.5:1 and non-text pairs at 3:1", () => {
    expect(CONTRAST_PAIRS.some((p) => p.min === 4.5)).toBe(true);
    expect(CONTRAST_PAIRS.some((p) => p.min === 3)).toBe(true);
    expect(CONTRAST_PAIRS.every((p) => p.min === 4.5 || p.min === 3)).toBe(true);
  });
});
