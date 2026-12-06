// The one Tamagui configuration: tokens (space, size, radius), the two themes and the media queries
// every component may branch on. Components never hold a literal colour, pixel or font name.
import { createFont, createTamagui, createTokens } from "tamagui";
import { themes } from "./theme";

const space = {
  0: 0,
  1: 4,
  2: 8,
  3: 12,
  4: 16,
  5: 20,
  6: 24,
  7: 32,
  8: 40,
  9: 56,
  10: 72,
} as const;
const size = { ...space, 4: 48, 5: 52, 6: 56, 7: 64, 8: 80, 9: 120, 10: 240 } as const;
const radius = { 0: 0, 1: 8, 2: 12, 3: 16, 4: 22, pill: 999 } as const;
const zIndex = { 0: 0, 1: 10, 2: 20, 3: 30, 4: 40, 5: 50 } as const;

const tokens = createTokens({ space, size, radius, zIndex, color: {} });

const scale = {
  size: { 1: 11, 2: 12, 3: 13, 4: 15, 5: 17, 6: 20, 7: 24, 8: 32, 9: 44 },
  lineHeight: { 1: 14, 2: 16, 3: 18, 4: 22, 5: 24, 6: 28, 7: 32, 8: 40, 9: 52 },
  weight: { 4: "400", 5: "500", 6: "600", 7: "700" },
  letterSpacing: { 4: 0, 8: -0.4, 9: -0.8 },
} as const;

const body = createFont({
  family: 'Inter, "SF Pro Text", system-ui, -apple-system, "Segoe UI", sans-serif',
  ...scale,
});
const heading = createFont({
  family: '"Space Grotesk", Inter, system-ui, -apple-system, "Segoe UI", sans-serif',
  ...scale,
});

export const config = createTamagui({
  tokens,
  fonts: { body, heading },
  themes,
  media: {
    touch: { pointer: "coarse" },
    hoverable: { hover: "hover" },
    /** The bottom tabs become a left sidebar from here. */
    sidebar: { minWidth: 860 },
    wide: { minWidth: 1180 },
  },
  settings: {
    styleCompat: "legacy",
    defaultFont: "body",
    allowedStyleValues: "somewhat-strict-web",
  },
});

export type KbConfig = typeof config;

declare module "tamagui" {
  interface TamaguiCustomConfig extends KbConfig {}
}
