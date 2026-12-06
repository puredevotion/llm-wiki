// The app's colours, one object per theme and the source of truth for every colour in it.
// Dark is the default: deep ink ground, electric cyan primary, violet secondary, amber warning,
// restrained green success, glass surfaces and thin luminous borders. Surfaces are opaque hex so
// contrast is computable; the "glass" look is added on top by backdrop blur and the glow tokens.
// Components name a colour by key and never hold a hex. test/unit/theme-contrast checks the pairs
// in CONTRAST_PAIRS against WCAG AA for every palette.

export interface Palette {
  bg: string;
  bgRaised: string;
  surface: string;
  surfaceHi: string;
  text: string;
  textMuted: string;
  border: string;
  primary: string;
  onPrimary: string;
  secondary: string;
  onSecondary: string;
  warning: string;
  success: string;
  danger: string;
  focus: string;
}

const dark: Palette = {
  bg: "#070b14",
  bgRaised: "#0c1220",
  surface: "#111a2c",
  surfaceHi: "#18253f",
  text: "#e8eefb",
  textMuted: "#9aabca",
  border: "#6283b5",
  primary: "#22d3ee",
  onPrimary: "#04222a",
  secondary: "#a78bfa",
  onSecondary: "#150c33",
  warning: "#fbbf24",
  success: "#4ade80",
  danger: "#fb7185",
  focus: "#67e8f9",
};

const light: Palette = {
  bg: "#f3f6fc",
  bgRaised: "#e9eef8",
  surface: "#ffffff",
  surfaceHi: "#f6f8fd",
  text: "#0b1220",
  textMuted: "#475672",
  border: "#7388ab",
  primary: "#0e7490",
  onPrimary: "#ffffff",
  secondary: "#6340d9",
  onSecondary: "#ffffff",
  warning: "#8f4a06",
  success: "#166534",
  danger: "#be123c",
  focus: "#0e7490",
};

export const palettes = { dark, light } as const;
export type ThemeKey = keyof typeof palettes;

export interface ContrastPair {
  readonly fg: keyof Palette;
  readonly bg: keyof Palette;
  /** 4.5 for text, 3 for non-text UI (borders of controls, focus ring). */
  readonly min: 4.5 | 3;
}

const TEXT_ON: readonly (keyof Palette)[] = ["bg", "bgRaised", "surface", "surfaceHi"];
const ACCENTS: readonly (keyof Palette)[] = [
  "primary",
  "secondary",
  "warning",
  "success",
  "danger",
];

export const CONTRAST_PAIRS: readonly ContrastPair[] = [
  ...TEXT_ON.map((bg): ContrastPair => ({ fg: "text", bg, min: 4.5 })),
  ...TEXT_ON.map((bg): ContrastPair => ({ fg: "textMuted", bg, min: 4.5 })),
  // Accent colours are used as text (links, status labels) on the ground and on cards.
  ...ACCENTS.flatMap((fg) =>
    (["bg", "surface"] as const).map((bg): ContrastPair => ({ fg, bg, min: 4.5 })),
  ),
  { fg: "onPrimary", bg: "primary", min: 4.5 },
  { fg: "onSecondary", bg: "secondary", min: 4.5 },
  { fg: "border", bg: "bg", min: 3 },
  { fg: "border", bg: "surface", min: 3 },
  { fg: "focus", bg: "bg", min: 3 },
  { fg: "focus", bg: "surface", min: 3 },
];
