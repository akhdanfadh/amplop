import { createFileRoute } from "@tanstack/react-router";
import { ForgotPasswordPage } from "@/features/identity/password-reset/forgot-password-page";

export const Route = createFileRoute("/_auth/_signed-out/forgot-password")({
  component: ForgotPasswordPage,
  head: () => ({ meta: [{ title: "Reset your password - amplop" }] }),
});
