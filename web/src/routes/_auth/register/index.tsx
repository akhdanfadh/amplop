import { createFileRoute } from "@tanstack/react-router";
import { RegisterPage } from "@/features/identity/registration/register-page";

export const Route = createFileRoute("/_auth/register/")({
  component: RegisterPage,
  head: () => ({ meta: [{ title: "Create an account - amplop" }] }),
});
