import type { ReactElement } from "react";
import { Outlet, createFileRoute } from "@tanstack/react-router";
import { OfflineBanner } from "@/components/offline-banner";
import { SignedOutLayout } from "@/components/signed-out-layout";

/**
 * The signed-out layout, for sign-in, setup, registration, password reset,
 * and email verification. Each page puts its content in a SignedOutPage.
 */
export const Route = createFileRoute("/_auth")({ component: AuthLayout });

function AuthLayout(): ReactElement {
  return (
    <SignedOutLayout logoLinks={true} banners={<OfflineBanner />}>
      <Outlet />
    </SignedOutLayout>
  );
}
