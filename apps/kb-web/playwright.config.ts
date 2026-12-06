// End-to-end tests run the production bundle (built with VITE_API_MOCK=1, so no backend is needed)
// behind `vite preview` in Chromium. KB_E2E_CHROMIUM points at a browser the machine already has.
import { defineConfig, devices } from "@playwright/test";

const PORT = Number(process.env["KB_E2E_PORT"] ?? 4175);
const executablePath = process.env["KB_E2E_CHROMIUM"];
const launchOptions = {
  ...(executablePath === undefined || executablePath === "" ? {} : { executablePath }),
  ...(process.getuid?.() === 0 ? { args: ["--no-sandbox"] } : {}),
};

export default defineConfig({
  testDir: "./test/e2e",
  testMatch: "**/*.spec.ts",
  outputDir: "./test-results/artifacts",
  reporter: [["list"]],
  fullyParallel: true,
  forbidOnly: Boolean(process.env["CI"]),
  retries: process.env["CI"] ? 2 : 0,
  timeout: 30_000,
  expect: { timeout: 8_000 },
  use: {
    baseURL: `http://127.0.0.1:${String(PORT)}`,
    // Playwright's routes cannot see requests a service worker answers; the app talks to the in-page
    // mock anyway, so the worker is not needed here.
    serviceWorkers: "block",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  webServer: {
    command: `VITE_API_MOCK=1 pnpm exec vite build && pnpm exec vite preview --host 127.0.0.1 --port ${String(PORT)} --strictPort`,
    url: `http://127.0.0.1:${String(PORT)}`,
    reuseExistingServer: !process.env["CI"],
    timeout: 120_000,
  },
  projects: [
    {
      name: "phone",
      use: { ...devices["Pixel 7"], launchOptions },
      grepInvert: /@desktop/,
    },
    {
      name: "desktop",
      use: { ...devices["Desktop Chrome"], viewport: { width: 1280, height: 800 }, launchOptions },
      grep: /@desktop/,
    },
  ],
});
