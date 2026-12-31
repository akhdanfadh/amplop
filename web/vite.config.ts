import { configDefaults, defineConfig, lazyPlugins } from "vite-plus";
import { tanstackStart } from "@tanstack/react-start/plugin/vite";
import viteReact from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { playwright } from "vite-plus/test/browser-playwright";
import { messageServer } from "./src/test/message-server";
import { fullSize } from "./src/test/viewport";
import { fakedTimers } from "./src/test/faked-timers";
import { waitBudgetMs } from "./src/test/wait-budget";
import { changeAddresses } from "./src/test/address-change";
import { generated, lint } from "./config/lint";
import { browserInContainer, connectOptions } from "./src/test/test-browser";
import { browserTests, testCodeOutOfBuild, tests } from "./config/test-code";

// Go server address for the dev proxy; override when it runs elsewhere.
// Unset or empty uses the default, as in the Go config.

const defaultProxyTarget = "http://127.0.0.1:8080";
const proxyTarget = process.env.AMPLOP_PROXY_TARGET || defaultProxyTarget;

export default defineConfig({
  // lazyPlugins skips loading the plugins when a command only reads
  // settings (lint, fmt); dev, build, and preview still load them.
  plugins: lazyPlugins(() => [
    // SPA mode: the build prerenders one HTML shell and the browser
    // renders every route. No SSR, no server functions.
    tanstackStart({ spa: { enabled: true } }),
    // Must come after tanstackStart.
    viteReact(),
    tailwindcss(),
    testCodeOutOfBuild(),
  ]),
  // A worker is bundled apart, so its bundle is checked too.
  worker: { plugins: () => [testCodeOutOfBuild()] },

  // Run modules in import order even when the bundle merges them into
  // shared chunks; without it, a chunk's top-level code can run before
  // code imported earlier, e.g. src/zod-config.ts. Costs about 6% more
  // JavaScript for the wrappers that enforce the order.
  build: { rolldownOptions: { output: { strictExecutionOrder: true } } },

  // Resolve the `@/` alias from tsconfig.json `paths`.
  resolve: { tsconfigPaths: true },

  // Forward API calls to Go and preserve Host for its Origin checks.
  // `pnpm preview` reuses this rule.
  server: { proxy: { "/api": { target: proxyTarget, changeOrigin: false } } },

  // Two test projects: unit tests run in Node; browser tests run in a real
  // Chromium that Playwright drives, so focus, pointer events, and layout
  // behave as in a browser. web/README.md, "Checks and tests", says what
  // that browser needs on each system.
  test: {
    // Before each test, in both projects: a global a test stubbed
    // (vi.stubGlobal), e.g. fetch, is the real one again, and a method a
    // test spied on (vi.spyOn) is the original. So a stub or spy belongs
    // in the test or a beforeEach; one made for a whole file is undone
    // before its first test.
    unstubGlobals: true,
    restoreMocks: true,
    projects: [
      {
        extends: true,
        test: {
          name: "unit",
          include: tests,
          // Setting exclude replaces Vitest's own, so it is kept.
          exclude: [...configDefaults.exclude, ...browserTests],
          environment: "node",
          setupFiles: ["src/test/setup.ts"],
        },
      },
      {
        extends: true,
        // Message bodies with the server's headers, for the message view.
        plugins: [messageServer()],
        // NOTE: React Aria's Virtualizer stops virtualizing, and keeps every
        // list scrolled to the top, when NODE_ENV is "test", which Vitest
        // sets, unless VIRT_ON is set too (react-aria's ScrollView,
        // updateSize). Browser tests check lists as they run in the app.
        define: { "process.env.VIRT_ON": JSON.stringify("1") },
        test: {
          name: "browser",
          include: browserTests,
          // Starts the browser server on Linux (src/test/test-browser.ts).
          globalSetup: ["src/test/test-browser.ts"],
          provide: { browserInContainer },
          // A vi.useFakeTimers() with no list of its own fakes only the
          // timers and date fakeClock fakes, so the page's frames stay real
          // and it keeps drawing.
          fakeTimers: { toFake: [...fakedTimers] },
          // In this order: browser-setup.ts's cleanup after each test
          // must run before setup.ts's checks, and the later file's
          // afterEach runs first.
          setupFiles: ["src/test/setup.ts", "src/test/browser-setup.ts"],
          // One budget for every retrying wait (wait-budget.ts).
          expect: { poll: { timeout: waitBudgetMs } },
          browser: {
            enabled: true,
            headless: true,
            // With `--browser.headless=false` the window shows the test's
            // page alone, at its size: Vitest's interface shrinks and cuts it.
            ui: false,
            provider: playwright({ connectOptions }),
            instances: [{ browser: "chromium" }],
            commands: { changeAddresses },
            // The size a test file's page opens at; browser-setup.ts sets
            // it again before each test.
            viewport: fullSize,
          },
        },
      },
    ],
  },

  // Oxfmt defaults, like gofmt: no style options to debate.
  fmt: {
    // Also skip the client and cn's tables from `pnpm generate`. They stay
    // linted, so a type error in them, e.g. a call that no longer fits
    // transport, still fails.
    ignorePatterns: [...generated, "src/api/generated/**", "src/lib/generated/**"],
    // Also sorts classes inside cn(...) and cva(...). If the stylesheet
    // moves, update the path: a missing file silently turns sorting off.
    sortTailwindcss: { stylesheet: "src/styles.css", functions: ["cn", "cva"] },
  },

  // The linter's settings and their reasons (config/lint.ts).
  lint,
});
