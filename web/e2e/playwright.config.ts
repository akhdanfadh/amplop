import { defineConfig, devices } from "@playwright/test";
import { connectOptions } from "../src/test/test-browser";

/**
 * The built-app check (scripts/check-app.sh, `make check-app`), which
 * starts the stack and passes its address and setup token.
 */
export default defineConfig({
  testDir: ".",
  globalSetup: "../src/test/test-browser.ts",
  // A retry would hide a check that fails by chance, like any other test.
  retries: 0,
  workers: 1,
  forbidOnly: true,
  // Setup hashes the password (Argon2id) and two-factor setup checks it
  // again; on a busy runner each can take seconds.
  timeout: 60_000,
  // Kept with a failed run on GitHub: every step, its screenshot, and the
  // console.
  outputDir: "../.playwright",
  reporter: "list",
  use: {
    ...devices["Desktop Chrome"],
    connectOptions,
    baseURL: process.env.CHECK_APP_URL,
    // Caddy serves localhost with a certificate from its own local CA,
    // which no browser trusts. This one browser accepts it.
    ignoreHTTPSErrors: true,
    trace: "retain-on-failure",
  },
});
