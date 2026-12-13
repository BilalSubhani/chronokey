import { defineConfig, devices } from "@playwright/test";

// Run through e2e/run.sh, which starts chronokey and records test data.
export default defineConfig({
  testDir: "e2e",
  outputDir: `${process.env.CHRONOKEY_E2E_OUT ?? "test-results"}/traces`,
  use: { baseURL: process.env.CHRONOKEY_UI_URL ?? "http://127.0.0.1:7390", trace: "retain-on-failure" },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
});
