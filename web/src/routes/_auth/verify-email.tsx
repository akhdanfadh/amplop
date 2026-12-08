import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { useLinkSecret } from "@/hooks/use-link-secret";
import { verifyEmailPath } from "@/features/identity/email-verification/path";
import { VerifyEmailPage } from "@/features/identity/email-verification/page";

export const Route = createFileRoute("/_auth/verify-email")({
  component: VerifyEmail,
  head: () => ({ meta: [{ title: "Verify your email address - amplop" }] }),
});

function VerifyEmail(): ReactElement {
  const secret = useLinkSecret(verifyEmailPath);

  return <VerifyEmailPage key={secret} secret={secret} />;
}
