import { createFileRoute } from "@tanstack/react-router";
import { ResetPasswordPage } from "@/features/identity/password-reset/reset-password-page";

export const Route = createFileRoute("/_auth/reset-password")({
  component: ResetPasswordPage,
  head: () => ({ meta: [{ title: "Choose a new password - amplop" }] }),
});
