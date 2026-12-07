// Vite build, dev server and Vitest in one file, the same shape as proef's apps/pwa.
//
// Deployment: the bundle is built with base "/" and served same-origin with /api/v1 on
// kb.home.arpa (see docs/architecture/web-static-serving.md). In development the dev server proxies
// /api to a running backend (KB_BACKEND_URL) so the client can use relative URLs unconditionally;
// with VITE_API_MOCK=1 no backend is needed at all.
import { readFileSync } from "node:fs";
import react from "@vitejs/plugin-react";
import { tamaguiAliases, tamaguiPlugin } from "@tamagui/vite-plugin";
import { VitePWA } from "vite-plugin-pwa";
import { defineConfig, type Plugin } from "vitest/config";
import { webManifest } from "./src/webManifest.ts";

function readPkgVersion(): string {
  const raw: unknown = JSON.parse(readFileSync(new URL("./package.json", import.meta.url), "utf8"));
  if (raw && typeof raw === "object" && "version" in raw && typeof raw.version === "string") {
    return raw.version;
  }
  throw new Error("package.json has no string version field");
}

const BACKEND_URL = process.env["KB_BACKEND_URL"] ?? "http://127.0.0.1:8080";

/** Emits /manifest.webmanifest for the configured base and serves the same body in dev. */
function webManifestPlugin(): Plugin {
  let base = "/";
  const body = (): string => `${JSON.stringify(webManifest(base), null, 2)}\n`;
  return {
    name: "kb-web-manifest",
    configResolved(config) {
      base = config.base;
    },
    configureServer(server) {
      server.middlewares.use(`${base}manifest.webmanifest`, (_req, res) => {
        res.setHeader("Content-Type", "application/manifest+json");
        res.end(body());
      });
    },
    transformIndexHtml() {
      return [
        {
          tag: "link",
          attrs: { rel: "manifest", href: `${base}manifest.webmanifest` },
          injectTo: "head",
        },
      ];
    },
    generateBundle() {
      this.emitFile({ type: "asset", fileName: "manifest.webmanifest", source: body() });
    },
  };
}

export default defineConfig({
  base: process.env["KB_WEB_BASE"] ?? "/",
  plugins: [
    react(),
    // Vitest runs the uncompiled components, so the Tamagui compiler stays out of its module graph.
    ...(process.env["VITEST"]
      ? []
      : [tamaguiPlugin({ config: "./src/ui/config.ts", components: ["@tamagui/core"] })]),
    VitePWA({
      strategies: "injectManifest",
      srcDir: "src",
      filename: "sw.ts",
      registerType: "autoUpdate",
      injectRegister: false,
      manifest: false,
      injectManifest: {
        globPatterns: [
          "index.html",
          "manifest.webmanifest",
          "icons/*.png",
          "assets/*.{js,css,svg}",
        ],
        // The Tamagui + RNW bundle is large; the shell must still precache in one piece.
        maximumFileSizeToCacheInBytes: 6 * 1024 * 1024,
      },
    }),
    webManifestPlugin(),
  ],
  resolve: { alias: process.env["VITEST"] ? [] : [...tamaguiAliases({ rnwLite: true })] },
  envPrefix: ["VITE_"],
  define: { __APP_VERSION__: JSON.stringify(readPkgVersion()) },
  server: {
    host: true,
    port: 5175,
    proxy: {
      "/api": { target: BACKEND_URL, changeOrigin: true },
      "/healthz": { target: BACKEND_URL, changeOrigin: true },
    },
  },
  build: { sourcemap: true, outDir: "dist", modulePreload: { polyfill: false } },
  test: {
    environment: "jsdom",
    globals: true,
    include: ["test/unit/**/*.test.{ts,tsx}"],
    setupFiles: ["test/support/setup.tsx"],
    testTimeout: 20_000,
    // TZ: day-bucket logic (due today, overdue) reads local time; tests must not depend on the host's.
    env: { VITE_API_BASE: "", VITE_API_MOCK: "", TZ: "UTC" },
    coverage: {
      provider: "v8",
      include: ["src/**/*.{ts,tsx}"],
      exclude: ["src/main.tsx", "src/sw.ts", "src/vite-env.d.ts", "src/ui/config.ts"],
      reporter: ["text-summary", "text"],
      thresholds: { lines: 90, statements: 90, functions: 85, branches: 80 },
    },
  },
});
