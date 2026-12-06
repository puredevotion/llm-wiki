// The two themes: a palette each (palette.ts) plus the non-colour values that differ between them:
// glow and shadow strengths, glass tint, and motion durations. Tamagui publishes every key as a CSS
// variable (--surface, --durBase, ...) on the root, so plain CSS (global.css) reads the same tokens.
import { palettes } from "./palette";

const motion = {
  durFast: "120ms",
  durBase: "220ms",
  durSlow: "420ms",
} as const;

export const themes = {
  dark: {
    ...palettes.dark,
    // hairline: the decorative 1px luminous edge of a card; controls use the 3:1 `border` token.
    hairline: "rgba(34, 211, 238, 0.22)",
    glass: "rgba(17, 26, 44, 0.72)",
    glow: "0 0 0 1px rgba(34, 211, 238, 0.28), 0 0 24px rgba(34, 211, 238, 0.12)",
    shFloat: "0 10px 30px rgba(0, 0, 0, 0.45)",
    ...motion,
  },
  light: {
    ...palettes.light,
    hairline: "rgba(14, 116, 144, 0.28)",
    glass: "rgba(255, 255, 255, 0.8)",
    glow: "0 0 0 1px rgba(14, 116, 144, 0.3), 0 0 20px rgba(14, 116, 144, 0.1)",
    shFloat: "0 10px 30px rgba(11, 18, 32, 0.12)",
    ...motion,
  },
} as const;
