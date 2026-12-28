// Setup for every browser test: the app's stylesheet and font, so
// components lay out, hide, and show as they do in the app, a fetch that
// never reaches
// the real API, the same page size at the start of each test, and the
// cleanup after each test, so a test file adds none for what it rendered,
// its messages for screen readers, its query clients, toasts, the
// connection, or storage.
import "../styles.css";
import { onlineManager } from "@tanstack/react-query";
import { afterEach, beforeEach, expect } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { cleanup } from "vitest-browser-react";
import { closeToasts } from "@/components/ui/toast";
import { layoutMatchers } from "./layout";
import { endQueryClients } from "./query-client";
import { fullSize } from "./viewport";

// NOTE: the app's font is declared with font-display: swap
// (@fontsource-variable/ibm-plex-sans), so text first draws in a fallback
// font and changes width when the font arrives, which can be part-way
// through a test that measures a width or a position. Loaded here, before
// any test draws, text has its final width from the first frame.
await document.fonts.load('1em "IBM Plex Sans Variable"');

expect.extend(layoutMatchers);

/**
 * The page's own fetch, which Vitest puts back before each test, sends
 * nothing to the API: a request for it with no fake server installed
 * fails as a lost connection does.
 *
 * NOTE: work a test left running can still read once its fake server is
 * gone, e.g. a navigation whose loader, a chunk loaded on first use, had
 * yet to run. Through Vite's dev proxy that read would reach whatever
 * listens on the Go server's port, and a 401 from there would end the
 * session on the next test's page.
 */
const pageFetch = globalThis.fetch;
globalThis.fetch = (input, init) => {
  const url = new URL(input instanceof Request ? input.url : input, location.href);
  if (url.origin === location.origin && url.pathname.startsWith("/api/"))
    return Promise.reject(new TypeError("No fake server is installed."));
  return pageFetch(input, init);
};

// Each test starts at the default size, whatever the test before it set.
beforeEach(async () => {
  await page.viewport(fullSize.width, fullSize.height);
});

// NOTE: Vitest runs afterEach hooks in reverse order of registration
// (sequence.hooks is "stack" by default), and registers the setup files'
// hooks in setupFiles' order, before a test file's own. So after a test
// its file's afterEach runs first, then this one, then setup.ts's, which
// checks the fake server's unanswered requests and puts the real timers
// back: by then the page is gone and no read is running. vite.config.ts
// lists setup.ts before this file for that.
afterEach(async () => {
  // 1. Unmount what the test rendered, first: a mounted list would read
  // again as its member's data ends.
  await cleanup();
  // 2. Take away its messages for screen readers. React Aria keeps them in a
  // live region of its own under <body>, and takes each away some seconds
  // later, in the middle of another test. After 1: a page still mounted could
  // add another, and React fails when it redraws a live region emptied under
  // it. A file's first message can come 100 ms late (from React Aria's
  // source, not documented), so it can still appear in the next test.
  for (const region of document.querySelectorAll("[aria-live]")) region.replaceChildren();
  // 3. Forget which controls had focus (focus-home): the next test's page is
  // a new one. After 1, as a press on nothing forgets only what has gone.
  // detail: with 0, React Aria takes it for a screen reader's press.
  document.body.dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 1 }));
  // 4. End the member's data and cancel the reads still running, while
  // the fake server still stands in for fetch.
  await endQueryClients();
  // A toast of a test that made no query client.
  closeToasts();
  // 5. Back online only now: a client still holding a paused request
  // would send it.
  onlineManager.setOnline(true);
  // Last: whatever the test kept that is not the member's, e.g. a theme.
  localStorage.clear();
  sessionStorage.clear();
});
