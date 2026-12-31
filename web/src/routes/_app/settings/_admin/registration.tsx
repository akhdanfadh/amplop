import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { getGetRegistrationSettingsQueryOptions } from "@/api/generated/amplop";
import { cachedLoader } from "@/api/cached-read";
import { RegistrationPage } from "@/features/identity/registration/page";

/**
 * registrationLoader reads what the page shows before it draws.
 */
const registrationLoader = cachedLoader(getGetRegistrationSettingsQueryOptions);

export const Route = createFileRoute("/_app/settings/_admin/registration")({
  loader: registrationLoader,
  component: Registration,
  head: () => ({ meta: [{ title: "Registration - amplop" }] }),
});

function Registration(): ReactElement {
  const { session } = Route.useRouteContext();
  return <RegistrationPage session={session} loaded={Route.useLoaderData()} />;
}
