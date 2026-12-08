import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { getGetSystemEmailQueryOptions } from "@/api/generated/amplop";
import { cachedLoader } from "@/api/cached-read";
import { SystemEmailPage } from "@/features/identity/system-email/page";

/**
 * systemEmailLoader reads what the page shows before it draws.
 */
const systemEmailLoader = cachedLoader(getGetSystemEmailQueryOptions);

export const Route = createFileRoute("/_app/settings/_admin/system-email")({
  loader: systemEmailLoader,
  component: SystemEmail,
  head: () => ({ meta: [{ title: "System email - amplop" }] }),
});

function SystemEmail(): ReactElement {
  const { session } = Route.useRouteContext();
  return <SystemEmailPage session={session} loaded={Route.useLoaderData()} />;
}
