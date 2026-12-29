import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { getGetTOTPStatusQueryOptions } from "@/api/generated/amplop";
import { cachedLoader } from "@/api/cached-read";
import { TwoFactorPage } from "@/features/identity/totp/page";

export const Route = createFileRoute("/_app/settings/security/two-factor")({
  loader: cachedLoader(getGetTOTPStatusQueryOptions),
  component: TwoFactor,
  head: () => ({ meta: [{ title: "Two-factor authentication - amplop" }] }),
});

function TwoFactor(): ReactElement {
  return <TwoFactorPage session={Route.useRouteContext().session} />;
}
