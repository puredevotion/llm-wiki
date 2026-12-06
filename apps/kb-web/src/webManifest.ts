// The web app manifest, emitted by vite.config.ts as manifest.webmanifest. Built per deploy base so
// id, start_url and scope always name the base the app is actually served under.
import { palettes } from "./ui/palette.ts";

export interface ManifestIcon {
  readonly src: string;
  readonly sizes: string;
  readonly type: string;
  readonly purpose: "any" | "maskable" | "monochrome";
}

export interface ManifestShortcut {
  readonly name: string;
  readonly short_name: string;
  readonly url: string;
  readonly icons: readonly ManifestIcon[];
}

export interface WebManifest {
  readonly name: string;
  readonly short_name: string;
  readonly description: string;
  readonly lang: string;
  readonly id: string;
  readonly start_url: string;
  readonly scope: string;
  readonly display: "standalone";
  readonly background_color: string;
  readonly theme_color: string;
  readonly icons: readonly ManifestIcon[];
  readonly shortcuts: readonly ManifestShortcut[];
}

/** The manifest for an app served under `base` (always ending in "/"). */
export function webManifest(base: string): WebManifest {
  const icon = (size: number, purpose: ManifestIcon["purpose"]): ManifestIcon => ({
    src: `${base}icons/icon-${String(size)}.png`,
    sizes: `${String(size)}x${String(size)}`,
    type: "image/png",
    purpose,
  });
  return {
    name: "Knowledge Base",
    short_name: "KB",
    description: "Tasks, projects, people and agent approvals for the personal knowledge base.",
    lang: "en",
    id: base,
    start_url: base,
    scope: base,
    display: "standalone",
    // The dark ground is the default theme; it is what shows before the bundle paints.
    background_color: palettes.dark.bg,
    theme_color: palettes.dark.bg,
    icons: [icon(192, "any"), icon(512, "any"), icon(512, "maskable")],
    // The router lives in the hash, so a shortcut is the base plus its #/route.
    shortcuts: [
      { name: "Tasks", short_name: "Tasks", url: `${base}#/tasks`, icons: [icon(192, "any")] },
      {
        name: "Approvals",
        short_name: "Approvals",
        url: `${base}#/approvals`,
        icons: [icon(192, "any")],
      },
    ],
  };
}
