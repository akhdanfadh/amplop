import type { QueryClient } from "@tanstack/react-query";
import {
  createBrowserHistory,
  createMemoryHistory,
  type RouterHistory,
} from "@tanstack/react-router";
import { onTestFinished } from "vite-plus/test";
import { AppShell } from "@/app/app-shell";
import { buildRouter } from "@/router";
import { routeTree } from "@/routeTree.gen";
import { rememberQueryClient } from "./query-client";
import { fakeServer, type Server } from "./server";

// NOTE: a test mounts the app in a <div> inside <body>, not on the
// document as the app's client entry does. The root route's shell would
// render <html> and <body> there, React would take the real <body> as its
// own, and its event dispatch would then loop forever on an event heard
// by a portal's container, e.g. any key press once a toast has shown
// (react/react#35480, #37065). The tests take the shell's behaviour
// without its document. Object.assign, since the generated root's options
// are typed as any route's, which lack shellComponent.
Object.assign(routeTree.options, { shellComponent: AppShell });

/**
 * appRouter returns the app's router (buildRouter), for a browser test,
 * at address, after it has loaded the page there, its guards' redirects
 * followed. server, which it installs, answers the app's requests; left
 * out, a visitor's server does, which knows no session. prepare gets the
 * router's query client before the first load, e.g. to seed the cache.
 * The client is router.options.context.queryClient; the setup ends its
 * data after the test (endQueryClients).
 *
 * It differs from the app's router in four ways: its history is in
 * memory, the root renders AppShell without the document (the NOTE
 * above), a failed read is not tried again, and a tab whose member is
 * gone opens no start page.
 */
export async function appRouter(
  address: string,
  server = fakeServer(),
  prepare?: (queryClient: QueryClient) => void,
) {
  return loadedRouter(createMemoryHistory({ initialEntries: [address] }), server, prepare);
}

/**
 * browserAppRouter is appRouter on the browser's own history, for a test of
 * what Back does to the address: a history in memory asks no leave warning on
 * Back. The test page has its own address back after the test.
 */
export async function browserAppRouter(address: string, server = fakeServer()) {
  const testAddress = location.pathname + location.search;
  window.history.replaceState(null, "", address);
  const history = createBrowserHistory();
  onTestFinished(() => {
    history.destroy();
    window.history.replaceState(null, "", testAddress);
  });
  return loadedRouter(history, server);
}

/**
 * loadedRouter returns the app's router on history, set up as appRouter says.
 */
async function loadedRouter(
  history: RouterHistory,
  server: Server,
  prepare?: (queryClient: QueryClient) => void,
) {
  server.install();
  const router = buildRouter(history);
  const queryClient = rememberQueryClient(router.options.context.queryClient);
  // The app tries a failed read again after 1 s, then 2 s, which a test
  // of a failure would wait out; api/retry.test.ts holds those rules.
  const options = queryClient.getDefaultOptions();
  queryClient.setDefaultOptions({ ...options, queries: { ...options.queries, retry: false } });
  // The new document would end the test page.
  router.options.context.openStartPage = () => undefined;
  prepare?.(queryClient);
  await router.load();
  return router;
}
