import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { useLinkSecret } from "@/hooks/use-link-secret";
import { completePath } from "@/features/identity/registration/path";
import { CompleteRegistrationPage } from "@/features/identity/registration/complete-page";

export const Route = createFileRoute("/_auth/register/complete")({
  component: CompleteRegistration,
  head: () => ({ meta: [{ title: "Create your account - amplop" }] }),
});

function CompleteRegistration(): ReactElement {
  const secret = useLinkSecret(completePath);

  return <CompleteRegistrationPage key={secret} secret={secret} />;
}
