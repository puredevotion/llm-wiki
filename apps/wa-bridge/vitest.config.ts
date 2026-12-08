import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    include: ["test/**/*.unit.test.ts"],
    coverage: {
      provider: "v8",
      include: ["src/**/*.ts"],
      // The Baileys adapter and the process entry point need a live WhatsApp session.
      exclude: ["src/baileys-socket.ts", "src/main.ts"],
    },
  },
});
