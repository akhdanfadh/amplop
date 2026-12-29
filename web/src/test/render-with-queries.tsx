import type { ReactElement } from "react";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { render } from "vitest-browser-react";
import { testQueryClient } from "./query-client";

/**
 * renderWithQueries renders component as render does, inside the provider of
 * client, a new testQueryClient() when left out: for a component that reads
 * the API but needs no router.
 */
export function renderWithQueries(
  component: ReactElement,
  client: QueryClient = testQueryClient(),
) {
  return render(component, {
    wrapper: ({ children }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  });
}
