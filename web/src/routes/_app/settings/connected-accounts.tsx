import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import type { QueryClient } from "@tanstack/react-query";
import {
  getListAccountProvidersQueryOptions,
  getListConnectedAccountsQueryOptions,
} from "@/api/generated/amplop";
import { cachedRead } from "@/api/cached-read";
import { isSessionEnded } from "@/api/session";
import { ConnectedAccountsPage } from "@/features/mail/connected-accounts/page";
import { connectSearch } from "@/features/mail/connected-accounts/search";

/**
 * connectedAccountsLoader reads what the page shows before it draws: the
 * accounts and the providers they can be connected with, side by side.
 *
 * DESIGN: both reads finish before either failure counts, and an ended
 * session wins: Promise.all would report only the first failure, so
 * amplop's own 401, answered after the other read's fault, would show the
 * failure view instead of the signed-out one.
 */
async function connectedAccountsLoader({ context }: { context: { queryClient: QueryClient } }) {
  const client = context.queryClient;
  const [list, providers] = await Promise.allSettled([
    cachedRead(client, getListConnectedAccountsQueryOptions()),
    cachedRead(client, getListAccountProvidersQueryOptions()),
  ]);
  if (list.status === "fulfilled" && providers.status === "fulfilled")
    return [list.value, providers.value] as const;
  const failures = [list, providers].flatMap((read) =>
    read.status === "rejected" ? [read.reason as unknown] : [],
  );
  throw failures.find(isSessionEnded) ?? failures[0];
}

export const Route = createFileRoute("/_app/settings/connected-accounts")({
  validateSearch: connectSearch,
  loader: connectedAccountsLoader,
  component: ConnectedAccounts,
  head: () => ({ meta: [{ title: "Connected accounts - amplop" }] }),
});

function ConnectedAccounts(): ReactElement {
  const { session } = Route.useRouteContext();
  const [loadedList, loadedProviders] = Route.useLoaderData();
  return (
    <ConnectedAccountsPage
      session={session}
      outcome={Route.useSearch().outcome}
      loadedList={loadedList}
      loadedProviders={loadedProviders}
    />
  );
}
