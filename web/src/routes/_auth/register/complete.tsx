import { createFileRoute } from "@tanstack/react-router";
import { CompleteRegistrationPage } from "@/features/identity/registration/complete-page";

export const Route = createFileRoute("/_auth/register/complete")({
  component: CompleteRegistrationPage,
  head: () => ({ meta: [{ title: "Create your account - amplop" }] }),
});
