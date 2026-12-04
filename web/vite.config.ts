import { configDefaults, defineConfig, lazyPlugins } from "vite-plus";
import { tanstackStart } from "@tanstack/react-start/plugin/vite";
import viteReact from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { playwright } from "vite-plus/test/browser-playwright";
import { messageServer } from "./src/test/message-server";
import { defaultViewport } from "./src/test/viewport";
import { fakedTimers } from "./src/test/faked-timers";
import { waitBudgetMs } from "./src/test/wait-budget";

// Written by the router plugin; it asks to be left unformatted and unlinted.
const generated = ["src/routeTree.gen.ts"];

// Browser storage, reached only through its helpers, which survive a
// browser refusing it. A new way to keep a value joins this list.
const storageHelpers = ["src/lib/theme.ts", "src/lib/local-store.ts", "src/features/mail/folds.ts"];
const storageMessage =
  "Reach browser storage only in the files storageHelpers names (vite.config.ts).";
// Every browser API that keeps data, as a global and on any object, e.g.
// window.localStorage or one taken apart from window. storage, a name too
// common to ban on any object, only on navigator. Not seen: a library
// that stores by itself, which joins only through review of
// package.json. Refused too: any object's own property named cookie,
// caches or indexedDB.
const storageApis = ["localStorage", "sessionStorage", "indexedDB", "caches", "cookieStore"];
const storageProperties = [
  ...[...storageApis, "cookie"].map((property) => ({ property, message: storageMessage })),
  { object: "navigator", property: "storage", message: storageMessage },
];

// Every way a script makes a request. Requests go through the transport
// (src/api/transport.ts), which ends the session on a 401, times out,
// and reads problems. Not seen: a library that requests by itself.
// Refused too: any object's own method named fetch, e.g. server.fetch().
const requestMessage =
  "Request through the generated client, which goes through src/api/transport.ts.";
const requestApis = ["fetch", "XMLHttpRequest", "EventSource", "WebSocket"];
const requestProperties = [...requestApis, "sendBeacon"].map((property) => ({
  property,
  message: requestMessage,
}));

// HTML set through the DOM would show a message body under the app's
// policy, as srcDoc would.
const htmlProperties = ["innerHTML", "outerHTML", "srcdoc", "insertAdjacentHTML"].map(
  (property) => ({ property, message: "Load a message body from its own address, in its frame." }),
);

const globalBans = (apis: string[], message: string) => apis.map((name) => ({ name, message }));

// Zod's email() refuses addresses the server takes.
const zodEmail = {
  object: "z",
  property: "email",
  message: "Check an address with emailAddress (src/api/validation.ts), as the server does.",
};

const formMessage = "Build a form with the form kit, src/components/form.";

// Every file named as a test, in either project. Kept under src/:
// .vitest/attachments has folders named after tests. A test file outside
// src/ runs in neither project, and the test rules below skip it.
const tests = ["src/**/*.{test,spec}.{ts,tsx,js,jsx,mts,cts,mjs,cjs}"];
// The browser project's tests, which run on a page; the unit project
// takes every other test under src/, so a misnamed test fails instead of
// never running.
const browserTests = ["src/**/*.browser.{test,spec}.{ts,tsx,js,jsx,mts,cts,mjs,cjs}"];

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
  ]),

  // Run modules in import order even when the bundle merges them into
  // shared chunks; without it, a chunk's top-level code can run before
  // code imported earlier, e.g. src/zod-config.ts. Costs about 5% more
  // JavaScript for the wrappers that enforce the order.
  build: { rolldownOptions: { output: { strictExecutionOrder: true } } },

  // Resolve the `@/` alias from tsconfig.json `paths`.
  resolve: { tsconfigPaths: true },

  // Forward API calls to Go and preserve Host for its Origin checks.
  // `pnpm preview` reuses this rule.
  server: { proxy: { "/api": { target: proxyTarget, changeOrigin: false } } },

  // Two test projects: unit tests run in Node; browser tests run in a real
  // Chromium that Playwright drives, so focus, pointer events, and layout
  // behave as in a browser. web/README.md says how to install that browser.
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
            provider: playwright(),
            instances: [{ browser: "chromium" }],
            // The size a test file's page opens at; browser-setup.ts sets
            // it again before each test.
            viewport: defaultViewport,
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

  lint: {
    // react-perf flags idiomatic inline handlers; import adds little over
    // TypeScript at these categories.
    plugins: ["eslint", "typescript", "unicorn", "oxc", "react", "jsx-a11y", "vitest"],
    jsPlugins: [
      { name: "vite-plus", specifier: "vite-plus/oxlint-plugin" },
      // Reads class names against the theme in src/styles.css.
      { name: "better-tailwindcss", specifier: "eslint-plugin-better-tailwindcss" },
    ],
    settings: {
      "better-tailwindcss": {
        entryPoint: "src/styles.css",
        // Besides className, cn(...) and cva(...): the plugin reads a string
        // only where its place says it holds classes, so a class string is
        // kept under a name ending in Class, Classes, or ClassName, e.g.
        // buttonClass or containerClassName. An object's value, e.g. a
        // column's meta.cellClassName, and an array's item are not read.
        selectors: {
          extends: [
            { kind: "attribute", name: "^\\w+Class(es|Name)?$" },
            { kind: "variable", name: "^\\w+Class(es|Name)?$" },
          ],
        },
      },
    },
    // Bug-finding categories fail the check. pedantic and style are
    // taste; restriction and nursery are opt-in or unstable.
    categories: { correctness: "error", suspicious: "error", perf: "error" },
    rules: {
      // Picked from pedantic. exhaustive-deps is already in correctness.
      "react/rules-of-hooks": "error",
      "no-fallthrough": "error",
      // Newer, barely documented duplicates of rules-of-hooks and
      // exhaustive-deps, which are ports of React's own ESLint plugin.
      "react/hooks": "off",
      "react/exhaustive-effect-dependencies": "off",
      // Obsolete since React 17: JSX no longer needs React in scope.
      "react/react-in-jsx-scope": "off",
      // Flags `from "vite"` in this file and `from "vitest"` anywhere,
      // as copied from plain-Vite docs; Vite+ wants `vite-plus` instead.
      "vite-plus/prefer-vite-plus-imports": "error",
      // A deprecated API still works but will go, e.g. Zod's isInt; the
      // message names the replacement. It also refuses
      // z.string().email(), whose check refuses addresses the server
      // takes.
      "typescript/no-deprecated": "error",
      "no-restricted-imports": [
        "error",
        {
          paths: [
            // shadcn add writes this import. The package's cn knows only
            // Tailwind's own scales; src/lib/cn.ts knows the theme's too,
            // e.g. text-snippet.
            { name: "cn", message: 'Import cn from "@/lib/cn", which knows the theme.' },
            // A generated mutation hook carries its operation's mutation
            // key, which other code waits on, e.g. useIsMutating.
            {
              name: "@tanstack/react-query",
              importNames: ["useMutation"],
              message: "Write with the operation's generated mutation hook, e.g. useCreateLabel().",
            },
            // The form kit carries the form rules: a request failure stays
            // out of the field errors, a field's error is named by its
            // aria-describedby. A form passes revalidateLogic to the kit
            // and reads its state with useSelector; the rest of TanStack
            // Form builds or draws a form. A type builds nothing.
            {
              name: "@tanstack/react-form",
              allowImportNames: ["revalidateLogic", "useSelector"],
              allowTypeImports: true,
              message: formMessage,
            },
            { name: "react-aria-components", importNames: ["Form"], message: formMessage },
            { name: "react-aria-components/Form", message: formMessage },
            // A collection on browser storage, and TanStack DB's IndexedDB
            // helpers, store what they hold there. @tanstack/react-db
            // exports them too.
            ...["@tanstack/db", "@tanstack/react-db"].map((name) => ({
              name,
              importNames: [
                "localStorageCollectionOptions",
                "indexedDBCollectionOptions",
                "createIndexedDB",
                "openDatabase",
                "deleteDatabase",
              ],
              message: storageMessage,
            })),
          ],
          patterns: [
            // A second library would also need its own exceptions to the
            // security headers, which only the production build sends.
            // These are the libraries shadcn's registry brings; any other
            // joins only through review of package.json.
            {
              group: [
                "@base-ui/**",
                "@base-ui-components/**",
                "@radix-ui/**",
                "radix-ui",
                "radix-ui/**",
                "vaul",
                "vaul/**",
                "sonner",
                "sonner/**",
              ],
              message: "Use React Aria, through src/components/ui.",
            },
            // A page's test opens the app's own routes through appRouter,
            // so it tests them as they are. Any import with a routes
            // segment, e.g. @/routes/_app or ../routes/_app, so another
            // folder named routes is refused too. Not refused: the route
            // tree, @/routeTree.gen, which appRouter builds the router from.
            {
              group: ["**/routes", "**/routes/**"],
              message:
                "Only the router uses src/routes; a test opens a page through appRouter (src/test/app-router.ts).",
            },
          ],
        },
      ],
      // A bare localStorage, fetch and the like; on an object, the
      // property bans below hold them.
      "no-restricted-globals": [
        "error",
        {
          globals: [
            ...globalBans(storageApis, storageMessage),
            ...globalBans(requestApis, requestMessage),
          ],
        },
      ],
      // Zod's email(); storage, requests and HTML on any object, e.g. one
      // taken apart from window.
      "no-restricted-properties": [
        "error",
        zodEmail,
        ...storageProperties,
        ...requestProperties,
        ...htmlProperties,
      ],
      // A message body in srcDoc or set as HTML would run under the app's
      // policy, which refuses the message's CSS, instead of its own, and in
      // the app's page its HTML would no longer be isolated.
      // react/iframe-missing-sandbox, in suspicious, refuses a frame
      // allowed both scripts and its origin, which could remove its own
      // sandbox. Not seen: a sandbox value from a variable, and HTML or a
      // sandbox set through setAttribute.
      "react/no-danger": "error",
      "react/forbid-dom-props": [
        "error",
        {
          forbid: [
            { propName: "srcDoc", message: "Load a message body from its own address." },
            // A length limit cuts a pasted value without a word; the
            // field's error says the limit instead.
            { propName: "maxLength", message: "Let the field's error say the length limit." },
          ],
        },
      ],
      // The same on any component, whatever its name, but a one-time
      // code's InputOTP, whose length is the code's. The rule reads the
      // name as written, so InputOTP imported under another name is
      // refused.
      "react/forbid-component-props": [
        "error",
        {
          forbid: [
            {
              propName: "maxLength",
              allowedFor: ["InputOTP"],
              message: "Let the field's error say the length limit.",
            },
          ],
        },
      ],
      // A plain <form> would skip the kit too.
      "react/forbid-elements": [
        "error",
        {
          forbid: [{ element: "form", message: formMessage }],
        },
      ],
      // An exception names the rule it lifts.
      "unicorn/no-abusive-eslint-disable": "error",
      // A class Tailwind does not build styles nothing, e.g. a typo or a
      // palette colour, which the theme resets. `dark` is the theme's own
      // class (src/lib/theme.ts): on an element, it darkens what is inside.
      "better-tailwindcss/no-unknown-classes": ["error", { ignore: ["^dark$"] }],
      // Two classes that set the same property leave the stylesheet's order
      // to pick, e.g. p-2 p-4.
      "better-tailwindcss/no-conflicting-classes": "error",
      // A Tailwind 3 name, e.g. flex-shrink-0, which the message replaces.
      "better-tailwindcss/no-deprecated-classes": "error",
      // Tailwind builds only the class names written out whole, so one
      // pieced together, e.g. `text-${size}`, builds nothing.
      "better-tailwindcss/no-concatenated-classes": "error",
    },
    overrides: [
      // Orval's generated code breaks three rules by design: it casts its
      // own types, reverses in place the arrays its header helper builds
      // itself, and turns each value of a repeated query parameter, e.g.
      // Search Conversations' from, into a string with String() whatever
      // its type. Only these rules are off there, and the import bans,
      // since it is the client they point to; every other rule and the
      // type check still apply.
      {
        files: ["src/api/generated/**"],
        rules: {
          "typescript/no-unsafe-type-assertion": "off",
          "unicorn/no-array-reverse": "off",
          "typescript/no-unnecessary-type-conversion": "off",
          "no-restricted-imports": "off",
        },
      },
      // cn build's tables cast typed arrays it already typed; only that
      // rule is off there.
      {
        files: ["src/lib/generated/**"],
        rules: { "typescript/no-unnecessary-type-assertion": "off" },
      },
      // The storage helpers keep the other bans.
      {
        files: storageHelpers,
        rules: {
          "no-restricted-globals": ["error", { globals: globalBans(requestApis, requestMessage) }],
          "no-restricted-properties": ["error", zodEmail, ...requestProperties, ...htmlProperties],
        },
      },
      // Tests and their kit read what the app stored, clear it, and send
      // the fake server requests. The z.email ban stays.
      {
        files: [...tests, "src/test/**"],
        rules: {
          "no-restricted-globals": "off",
          "no-restricted-properties": ["error", zodEmail],
        },
      },
      // A browser test fakes the clock with fakeClock() and moves fake time
      // with its advance (src/test/clock.ts), which waits for the page to
      // draw what the timers changed; Vitest's own moves return before it
      // has, and its own fake timers let waits move them. It waits
      // with src/test/wait.ts, which has the browser tests' budget
      // (wait-budget.ts); vi.waitFor's and vi.waitUntil's own is 1 s.
      {
        files: browserTests,
        rules: {
          "vitest/no-restricted-vi-methods": [
            "error",
            {
              ...Object.fromEntries(
                [
                  "advanceTimersByTime",
                  "advanceTimersByTimeAsync",
                  "advanceTimersToNextFrame",
                  "advanceTimersToNextTimer",
                  "advanceTimersToNextTimerAsync",
                  "runAllTimers",
                  "runAllTimersAsync",
                  "runOnlyPendingTimers",
                  "runOnlyPendingTimersAsync",
                  "setTimerTickMode",
                ].map((method) => [
                  method,
                  "Move fake time with fakeClock()'s advance, which waits for the page to draw.",
                ]),
              ),
              waitFor: "Wait with waitFor from @/test/wait, which has the browser tests' budget.",
              waitUntil: "Wait with waitFor from @/test/wait, which has the browser tests' budget.",
              useFakeTimers:
                "Fake the clock with fakeClock() from @/test/clock, which no wait moves.",
            },
          ],
          // Refuses an async check passed to wait.ts's waitFor or
          // repeatUntil's reached: an expect.element in it waits for the
          // test's remaining time, so the wait around it would never look
          // twice. In browser tests it also refuses a promise as a
          // condition and an async event handler. Gaps: repeatUntil's act
          // is async by design, so an expect.element there passes; an
          // async expect.poll callback passes, and so does a per-call
          // timeout on expect.poll; neither rule reaches a
          // helper outside a browser test, e.g. in src/test; and vi's
          // methods under another name, e.g. destructured, pass the rule
          // above.
          "typescript/no-misused-promises": "error",
        },
      },
    ],
    ignorePatterns: generated,
    options: {
      // Also type-check, so lint is the one check of types too.
      typeAware: true,
      typeCheck: true,
      // An exception that lifts nothing fails, so none outlives its cause.
      reportUnusedDisableDirectives: "error",
    },
  },
});
