import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./tests",
  testMatch: "real-coordination.spec.ts",
  outputDir: "test-results/coordination/artifacts",
  timeout: 240000,
  workers: 1,
  reporter: [
    ["list"],
    ["json", { outputFile: "test-results/coordination/results.json" }],
  ],
  use: { trace: "retain-on-failure" },
});
