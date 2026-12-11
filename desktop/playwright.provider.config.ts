import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./tests",
  testMatch: "real-provider.spec.ts",
  outputDir: "test-results/provider/artifacts",
  timeout: 180000,
  workers: 1,
  reporter: [
    ["list"],
    ["json", { outputFile: "test-results/provider/results.json" }],
  ],
  use: { trace: "retain-on-failure" },
});
