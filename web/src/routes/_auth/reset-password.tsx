import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { useLinkSecret } from "@/hooks/use-link-secret";
import { resetPath } from "@/features/identity/password-reset/path";
import { ResetPasswordPage } from "@/features/identity/password-reset/reset-password-page";

export const Route = createFileRoute("/_auth/reset-password")({
  component: ResetPassword,
  head: () => ({ meta: [{ title: "Choose a new password - amplop" }] }),
});

function ResetPassword(): ReactElement {
  const secret = useLinkSecret(resetPath);

  return <ResetPasswordPage key={secret} secret={secret} />;
}
