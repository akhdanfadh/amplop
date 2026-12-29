import type { OxlintConfig } from "vite-plus/lint";
import { browserTests, testCode } from "./test-code";

// The linter's settings, which vite.config.ts hands to Vite+ (vp lint):
// the bans that keep data in and out, what may import what, and the
// rules picked beyond the bug-finding categories, each with its reason.

/**
 * Written by the router plugin; it asks to be left unformatted and unlinted.
 */
export const generated = ["src/routeTree.gen.ts"];

/**
 * Browser storage, reached only through its helpers, which survive a
 * browser refusing it. A new way to keep a value joins this list.
 */
const storageHelpers = ["src/lib/theme.ts", "src/lib/local-store.ts"];
const storageMessage =
  "Reach browser storage only in the files storageHelpers names (web/config/lint.ts).";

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

// Every way a script makes a request. Requests go through transport,
// which ends the session on amplop's 401, times out, and reads problems.
// Not seen: a library that requests by itself.
// Refused too: any object's own method named fetch, e.g. server.fetch().

const requestMessage =
  "Request through the generated client, which goes through src/api/transport.ts.";
const requestApis = ["fetch", "XMLHttpRequest", "EventSource", "WebSocket"];
const requestProperties = [...requestApis, "sendBeacon"].map((property) => ({
  property,
  message: requestMessage,
}));

/**
 * HTML set through the DOM would show a message body under the app's
 * policy, as srcDoc would.
 */
const htmlProperties = ["innerHTML", "outerHTML", "srcdoc", "insertAdjacentHTML"].map(
  (property) => ({ property, message: "Load a message body from its own address, in its frame." }),
);

/**
 * A query collection's own writes, on any object. A row written past storeRows
 * or removeRows could come back as an older read has it. Test code may write
 * one to set up a collection.
 */
const rowWrites = ["writeInsert", "writeUpdate", "writeUpsert", "writeDelete", "writeBatch"].map(
  (property) => ({
    property,
    message:
      "Write mail's rows with storeRows or removeRows (src/features/mail/conversations/mail-data.ts).",
  }),
);

const globalBans = (apis: string[], message: string) => apis.map((name) => ({ name, message }));

/**
 * Zod's email() refuses addresses the server takes.
 */
const zodEmail = {
  object: "z",
  property: "email",
  message: "Check an address with emailAddress (src/api/validation.ts), as the server does.",
};

const formMessage = "Build a form with the form kit, src/components/form.";

/**
 * The libraries and names no file imports, each with its reason.
 */
const libraryImports = {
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
    // Held work alone keeps the page when its session ends, and Sign out
    // would drop it without a question. useUnsentWork tells both, and
    // disables this rule on its import. Not seen: a relative import, which
    // only src/api writes.
    {
      name: "@/api/session-end",
      importNames: ["useHeldWork"],
      message:
        "Tell unsent work with useUnsentWork (src/components/leave-warning.tsx), so Sign out asks about it too.",
    },
    // The form kit carries the form rules: when a form checks its fields,
    // that a request failure stays out of the field errors, and that a
    // field's error is named by its aria-describedby. A form reads its
    // state with useSelector; the rest of TanStack Form builds or draws a
    // form. A type builds nothing.
    {
      name: "@tanstack/react-form",
      allowImportNames: ["useSelector"],
      allowTypeImports: true,
      message: formMessage,
    },
    // The two hooks hold the rules every page-wide shortcut and Escape
    // keep, e.g. that it acts once however long the keys are held, which
    // the library's own hooks leave to each call. Each disables this rule
    // on its import, and so does src/lib/shortcut.ts, which picks the word
    // for the key.
    {
      name: "@tanstack/react-hotkeys",
      message:
        "A page-wide shortcut goes through usePageShortcut (src/hooks/use-page-shortcut.ts), and Escape through usePageEscape (src/hooks/use-page-escape.ts).",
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
};

// What may import what, under src/. A folder imports only the folders
// after it on this line:
//
//   routes/, app/, the test kit's start, and the files in src/
//     -> features/ -> components/ -> api/ -> hooks/ -> lib/
//
// - lib, api, hooks and components are shared code, in layers: what
//   every page loads never depends on a page, and the lower a file is,
//   the less it pulls in, e.g. the account data (api) loads no
//   component, and a hook in hooks/ knows no server. An upper layer that
//   must hear from a lower one registers with it, as onAccountDataClear's
//   callers do.
// - features/ holds the server's two areas, identity and mail, and each
//   area one folder per feature, or per piece that several of its features
//   share: `features/<area>/<feature>/`. Inside an area, features import
//   each other freely. The areas never import each other, so either can be
//   read and changed without the other: what both need is shared code, and
//   what puts them together is a route or the frame. features/ and the two
//   area folders hold folders only, since a file directly in one would
//   belong to no feature: such a file imports nothing of the app, and
//   nothing imports it. Shared code imports no feature.
// - app/ is the frame around the pages. With routes/, the files in src/,
//   e.g. the router, and the test kit's start, it is the only code that
//   puts features together, so only they import it, or a file in src/.
// - test/ is the test kit. Its start (testKitStart) sits on the top
//   line. The rest, e.g. the fake server or the clock, imports no feature
//   and not the frame, since a helper for every test knows neither.
// - Test code is a test file, or a file in a test folder: src/test, the
//   test kit, and a feature's own test/, its tests' helpers. Only test
//   code imports it, and a build that bundles any fails
//   (testCodeOutOfBuild), so no fake server or test step reaches it.
//
// Test code follows its folder's rules as the app's code does, and may
// also import test code, so a test imports directly only what its folder
// may. A page's test still loads the whole app through appRouter, as a
// member's browser does.
//
// The rules read an import's text, so below the top line an import that
// leaves its folder is written from @/, one way: noParent refuses a path
// with a .. step or an empty one, and an @/ path with a . step. Not seen:
// what a file receives without importing it, e.g. a component passed as
// a prop or a feature's name written into shared code; an import whose
// path is computed, or one import.meta.glob makes; a new folder under
// src/ as something others import, until it has its line and its place
// in the layers; a third area likewise, until each area's line refuses
// it; a file directly in features/ or an area folder that imports nothing
// of the app and that nothing imports; and files outside src/, e.g.
// vite.config.ts, which imports the test kit for the test projects.
//
// NOTE: no group here uses a negation ("!..."): Oxlint applies it to
// every group of the rule, not only its own, so a "!@/lib/**" meant for
// one group would let "@/lib/../features/x" past noParent too.

type ImportGroup = { group: string[]; message: string };
const noLayers = (...folders: string[]): ImportGroup => ({
  group: folders.map((folder) => `@/${folder}/**`),
  message:
    "Shared code is layered: components, then api, then hooks, then lib, and a folder imports only the ones after it. Move what both need down, or let the upper file register with the lower one, as onAccountDataClear's callers do. A test follows its folder's rules too: a test that needs an upper layer belongs with that layer.",
});
const noFeature: ImportGroup = {
  group: ["@/features/**"],
  message:
    "Shared code, and the test kit's helpers, import no feature. Take what it needs as a prop or a callback, or let the feature register with it, as onAccountDataClear's callers do. A test follows its folder's rules too: a test that needs a feature belongs in that feature.",
};
/**
 * NOTE: "@/*" matches a file directly in src/, e.g. @/router, and not
 * @/lib/cn: Oxlint's * stops at a /. Under ESLint's matching it would
 * match everything under @/lib too, and every import of shared code
 * would be refused at once.
 */
const noFrame: ImportGroup = {
  group: ["@/app/**", "@/*"],
  message:
    "Only src/routes, src/app, the test kit's start (appRouter, the tests' setup) and the files in src/ import src/app or a file in src/, e.g. the router. What a feature gives the frame goes through shared code, e.g. useTopBarSlot (src/components/top-bar-slot.tsx). A page's test opens it in the frame through appRouter (src/test/app-router.ts); a test of how the frame lays out what features put in it sits in src/app.",
};
const noArea = (other: string): ImportGroup => ({
  group: [`@/features/${other}/**`],
  message:
    "Identity and mail never import each other. Move what both need to shared code (components, api, hooks or lib), or let what puts the two together, a route or src/app, hand it over as a prop or a callback. A test follows its folder's rules too: a test that needs both areas belongs with what puts them together, e.g. in src/app.",
});
const noImportFromLoose: ImportGroup = {
  group: ["@/**", "./**"],
  message:
    "A feature's code lives in its folder inside an area: features/identity/<feature>/ or features/mail/<feature>/. Put this file in one, in a folder of its own there if several features share it, or in shared code if both areas need it.",
};
const noImportOfLoose: ImportGroup = {
  group: ["**/features/*", "**/features/*/*"],
  message:
    "features/ and its two area folders hold folders only, so nothing imports a file directly in one. Move it into a feature's folder, a folder of its own if several features of the area share it, or shared code if both areas need it.",
};
const noKit: ImportGroup = {
  group: ["**/test", "**/test/**", "**/*.test", "**/*.test.*", "**/*.spec", "**/*.spec.*"],
  message:
    "Only test code imports test code: a test file, or a test folder (src/test, or a feature's test/). Keep what the app needs in the app's own folders.",
};
const noPlace: ImportGroup = {
  group: ["@/**"],
  message:
    "This file's folder has no line in the import rules (overrides in web/config/lint.ts). Until it has one, it imports nothing from src/.",
};
const noParent: ImportGroup = {
  group: ["**/..", "**/../**", "@/**/.", "@/**/./**", "**//**"],
  message:
    'Write an import that leaves its folder from "@/", e.g. "@/lib/cn": the import rules read that text.',
};

/**
 * importRule returns the no-restricted-imports setting that refuses the
 * libraries above, any import of a file directly in features/ or an area
 * folder (noImportOfLoose), and groups.
 *
 * NOTE: an override's options replace the base rule's instead of adding
 * to them, so every override that sets this rule starts from
 * libraryImports, or the library bans would end in its folders.
 */
const importRule = (...groups: ImportGroup[]): ["error", typeof libraryImports] => [
  "error",
  { ...libraryImports, patterns: [...libraryImports.patterns, noImportOfLoose, ...groups] },
];

/**
 * A type written as import("...") is no import statement, so the import
 * rules would not see it; in the folders they hold, import type is the
 * one way.
 */
const typeImports: ["error", { disallowTypeAnnotations: boolean }] = [
  "error",
  { disallowTypeAnnotations: true },
];

/**
 * The test kit's start, on the top line: appRouter builds the app's
 * router with its frame; setup.ts loads the app's Zod settings
 * (src/zod-config.ts), a file in src/, into every test; and
 * browser-setup.ts loads the stylesheet into every browser test, as the
 * root route does, by a ../ path.
 */
const testKitStart = ["src/test/app-router.ts", "src/test/setup.ts", "src/test/browser-setup.ts"];

/**
 * held returns the overrides that, in files, refuse the imports in groups,
 * and in the app's code also any import of test code.
 *
 * NOTE: the second override replaces the first's no-restricted-imports in
 * the app's code (importRule's NOTE), so it repeats groups; test code,
 * which it leaves out, keeps the first.
 */
const held = (files: string[], ...groups: ImportGroup[]) => [
  {
    files,
    rules: {
      "no-restricted-imports": importRule(...groups),
      "typescript/consistent-type-imports": typeImports,
    },
  },
  {
    files,
    excludeFiles: testCode,
    rules: { "no-restricted-imports": importRule(...groups, noKit) },
  },
];

/**
 * The layout routes that draw what surrounds their pages, e.g. the root's
 * document or the mail frame. A new one joins this list.
 */
const layoutRoutes = [
  "src/routes/__root.tsx",
  "src/routes/_app.tsx",
  "src/routes/_app/_mail.tsx",
  "src/routes/_app/settings.tsx",
  "src/routes/_auth.tsx",
];

export const lint = {
  // react-perf flags idiomatic inline handlers. import is on for the
  // import rules below; at these categories it adds little over
  // TypeScript.
  plugins: ["eslint", "typescript", "unicorn", "oxc", "react", "jsx-a11y", "vitest", "import"],
  jsPlugins: [
    { name: "vite-plus", specifier: "vite-plus/oxlint-plugin" },
    // Reads class names against the theme in src/styles.css.
    { name: "better-tailwindcss", specifier: "eslint-plugin-better-tailwindcss" },
    // Oxlint reserves the name jsdoc for its own plugin. Pinned exactly in
    // package.json: the rule's docs call it experimental, so a release may
    // change what it reports or what its fix writes.
    { name: "jsdoc-js", specifier: "eslint-plugin-jsdoc" },
  ],
  settings: {
    "better-tailwindcss": {
      entryPoint: "src/styles.css",
      // Besides className, cn(...) and cva(...): the plugin reads a string
      // only where its place says it holds classes, so a class string is
      // kept under a name ending in Class, Classes, or ClassName, e.g.
      // buttonClass or containerClassName. An object's value and an
      // array's item are not read.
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
    // Flags `from "vite"` in vite.config.ts and `from "vitest"` anywhere,
    // as copied from plain-Vite docs; Vite+ wants `vite-plus` instead.
    "vite-plus/prefer-vite-plus-imports": "error",
    // A deprecated API still works but will go, e.g. Zod's isInt; the
    // message names the replacement. It also refuses
    // z.string().email(), whose check refuses addresses the server
    // takes.
    "typescript/no-deprecated": "error",
    "no-restricted-imports": importRule(),
    // No file imports in a circle at run time: which module of a
    // circle runs first would depend on which one the app happens to
    // load first. An import of types alone (import type, or a type
    // marked in braces) is erased by the build and does not count, so
    // a circle of types is ended by marking it.
    "import/no-cycle": "error",
    // A module imported only for what it does as it loads: Zod's
    // settings, which must run before any schema is made
    // (src/zod-config.ts), and the tests' stylesheet. Another one is a
    // decision, and joins this list as its import is written.
    "import/no-unassigned-import": [
      "error",
      { allow: ["@/zod-config", "./zod-config", "../styles.css"] },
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
    // taken apart from window; and mail's rows.
    "no-restricted-properties": [
      "error",
      zodEmail,
      ...storageProperties,
      ...requestProperties,
      ...htmlProperties,
      ...rowWrites,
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
    // pieced together, e.g. `text-${size}`, builds nothing, unless
    // `@source inline` in src/styles.css lists it, as it does the account
    // colours'.
    "better-tailwindcss/no-concatenated-classes": "error",
    // One spelling per style, the one Tailwind's own tools suggest, e.g.
    // wrap-break-word for break-words, p-2 for px-2 py-2, text-xs/5 for
    // text-xs leading-5. `pnpm fix` rewrites it.
    "better-tailwindcss/enforce-canonical-classes": "error",
    // Windows' contrast themes drop fills and shadows, and nobody checks
    // the app in one (DESIGN.md "Known limits"). Not caught: a
    // forced-color-adjust-* utility, and a forced-colors media rule in a
    // stylesheet.
    "better-tailwindcss/no-restricted-classes": [
      "error",
      {
        restrict: [
          {
            pattern: "^(.*:)?(not-)?forced-colors:.*$",
            message:
              'Remove this class: amplop keeps no mark for contrast themes (web/DESIGN.md "Known limits").',
          },
          // A tint's strength differs by theme, and shadcn's components
          // arrive with strengths of their own. Not caught: a class in an
          // object's value (see settings).
          {
            pattern: "^(.*:)?bg-(destructive|success|warning|info)/.+$",
            message:
              "Use the status's tint token, e.g. bg-destructive-tint: its strength is set once for each theme, in src/styles.css.",
          },
          // shadcn's fade, which its components may arrive with. Not caught:
          // a class in an object's value (see settings).
          {
            pattern: "^(.*:)?scroll-fade(-.*)?$",
            message:
              "Use edge-fade-y, whose comment in src/styles.css says what is wrong with shadcn's.",
          },
        ],
      },
    ],
    // TypeScript's tools show on hover only a /** */ comment, so a //
    // above a declaration tells nothing to whoever meets the name
    // elsewhere. Held where a name is declared: at a module's top level
    // or in a declared module, and for a member of a type, interface,
    // class or enum; `pnpm fix` rewrites the comment. A comment about
    // several declarations stands a blank line above them and is left
    // alone. Not held, since their comments are reasons: a value in an
    // object, a statement or declaration inside a function, and a call
    // such as test(...). Nor a re-export, whose comment TypeScript shows
    // nowhere. Not seen: a comment above a directive or marker that
    // allowedPrefixes names, above a declaration; and what the comment
    // says. A // written under a doc comment is reported too, and the fix
    // makes it a second doc comment, which hides the first on hover: merge
    // the two by hand.
    //
    // NOTE: Oxlint (1.93.0) can end a --fix run that adds comment lines
    // with an exit 1 and findings at stale positions, so run `pnpm lint`
    // again before trusting them.
    "jsdoc-js/convert-to-jsdoc-comments": [
      "error",
      {
        // The default, named as enforceJsdocLineStyle is: a plain /* */
        // shows on hover no more than a //.
        lineOrBlockStyle: "both",
        // Exact markers, since a prefix such as "oxlint-" would also pass a
        // comment that starts with a name, e.g. oxlint-tsgolint. A
        // triple-slash directive (its text starts "/ <reference" or
        // "/<reference"), the formatter's ignore comments and an editor's
        // region markers work only as //. A list given replaces the
        // plugin's own, which also passed @license, istanbul, c8 and v8
        // comments; none is used here.
        allowedPrefixes: [
          "@ts-",
          "/ <reference",
          "/<reference",
          "oxlint-disable",
          "oxlint-enable",
          "eslint-disable",
          "eslint-enable",
          "prettier-ignore",
          "oxfmt-ignore",
          "#region",
          "#endregion",
        ],
        contexts: [
          ":matches(Program, TSModuleBlock) > :matches(FunctionDeclaration, TSDeclareFunction, VariableDeclaration, ClassDeclaration, TSInterfaceDeclaration, TSTypeAliasDeclaration, TSEnumDeclaration, TSModuleDeclaration)",
          ":matches(Program, TSModuleBlock) > ExportNamedDeclaration > :matches(FunctionDeclaration, TSDeclareFunction, VariableDeclaration, ClassDeclaration, TSInterfaceDeclaration, TSTypeAliasDeclaration, TSEnumDeclaration, TSModuleDeclaration)",
          ":matches(Program, TSModuleBlock) > ExportDefaultDeclaration",
          "TSInterfaceBody > *",
          "TSTypeLiteral > *",
          "ClassBody > :not(StaticBlock)",
          "TSEnumMember",
        ],
        // Its default checks a variable, a type member and a class property
        // also for a comment after it on the same line, so a comment that
        // ends a line, in a function too, would be reported. Its check
        // before them only repeats contexts.
        contextsBeforeAndAfter: [],
        // The default, named so the fix keeps writing /** and */ on lines
        // of their own if the default changes.
        enforceJsdocLineStyle: "multi",
      },
    ],
    // Every comment sits on the line above what it explains, where the doc
    // comment rule looks. The formatter puts a comment written above a
    // ternary's branch on that branch's line: put it above the whole
    // expression, or write the branches as if statements. Move a comment it
    // refuses before running `pnpm fix`: the doc comment fix takes a comment
    // that ends the line above a declaration into that declaration's doc.
    "no-inline-comments": "error",
  },
  overrides: [
    // What may import what (the comment above ImportGroup says why). A
    // later override replaces an earlier one, so the first is the rule
    // for whatever no later line names, e.g. a new folder under src/,
    // which imports nothing from src/ until it is given its line. All come
    // before the generated client's override, which turns the import
    // bans off there.
    ...held(["src/**"], noPlace, noParent),
    ...held(["src/lib/**"], noLayers("hooks", "api", "components"), noFeature, noFrame, noParent),
    ...held(["src/hooks/**"], noLayers("api", "components"), noFeature, noFrame, noParent),
    ...held(["src/api/**"], noLayers("components"), noFeature, noFrame, noParent),
    ...held(["src/components/**"], noFeature, noFrame, noParent),
    ...held(["src/features/*", "src/features/*/*"], noImportFromLoose, noParent),
    ...held(["src/features/identity/*/**"], noArea("mail"), noFrame, noParent),
    ...held(["src/features/mail/*/**"], noArea("identity"), noFrame, noParent),
    ...held(["src/test/**"], noFeature, noFrame, noParent),
    ...held(["src/app/**", "src/routes/**", ...testKitStart, "src/*.{ts,tsx}"]),
    // A route file nests no element inside another, so it hands its page
    // what the route read as props and cannot build a page's markup: a
    // page lives in its feature, beside its test, text and forms. A layout
    // (layoutRoutes) draws what surrounds its pages, so it is exempt; a
    // route that hands its page the child route's <Outlet /> disables the
    // rule on that line. Not seen: text or an expression inside an
    // element, JSX first held in a variable, and a choice between elements
    // by if or ?:.
    {
      files: ["src/routes/**"],
      excludeFiles: layoutRoutes,
      rules: { "react/jsx-max-depth": ["error", { max: 0 }] },
    },
    // Orval's generated code breaks three rules by design: it casts its
    // own types, reverses in place the arrays its header helper builds
    // itself, and turns each value of a repeated query parameter, e.g.
    // Search Conversations' from, into a string with String() whatever
    // its type. Only these rules are off there, the import bans, since it
    // is the client they point to, and the two comment rules, since Orval
    // writes those comments: they find nothing there today, and the
    // settings guard Orval's output as it changes. Every other rule and the
    // type check still apply.
    {
      files: ["src/api/generated/**"],
      rules: {
        "typescript/no-unsafe-type-assertion": "off",
        "unicorn/no-array-reverse": "off",
        "typescript/no-unnecessary-type-conversion": "off",
        "no-restricted-imports": "off",
        "jsdoc-js/convert-to-jsdoc-comments": "off",
        "no-inline-comments": "off",
      },
    },
    // cn build's tables cast typed arrays it already typed, and it writes
    // its comments, as //; only that rule and the two comment rules are off
    // there.
    {
      files: ["src/lib/generated/**"],
      rules: {
        "typescript/no-unnecessary-type-assertion": "off",
        "jsdoc-js/convert-to-jsdoc-comments": "off",
        "no-inline-comments": "off",
      },
    },
    // The storage helpers keep the other bans.
    {
      files: storageHelpers,
      rules: {
        "no-restricted-globals": ["error", { globals: globalBans(requestApis, requestMessage) }],
        "no-restricted-properties": [
          "error",
          zodEmail,
          ...requestProperties,
          ...htmlProperties,
          ...rowWrites,
        ],
      },
    },
    // Test code reads what the app stored, clears it, and sends the fake
    // server requests. The z.email ban stays.
    {
      files: testCode,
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
        // A test may assert through a helper alone, whose name then starts
        // with expect. The rest are the rule's own defaults.
        "vitest/expect-expect": [
          "error",
          { assertFunctionNames: ["expect*", "assert", "assertType"] },
        ],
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
} satisfies OxlintConfig;
