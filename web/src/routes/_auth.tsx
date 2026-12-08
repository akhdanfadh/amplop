import type { ReactElement } from "react";
import { Link, Outlet, createFileRoute } from "@tanstack/react-router";
import { Logo } from "@/components/logo";
import { OfflineBanner } from "@/components/offline-banner";

/**
 * The signed-out layout (DESIGN.md "Settings and signed-out pages"): the
 * logo over one column centred both ways on the muted surface, for
 * sign-in, setup, registration, password reset, and email verification.
 * Each page puts its content in a SignedOutPage.
 */
export const Route = createFileRoute("/_auth")({ component: AuthLayout });

function AuthLayout(): ReactElement {
  return (
    <div className="flex min-h-svh flex-col bg-muted">
      <OfflineBanner />
      {/* A container, so content laid out by its width, e.g. the setup's
          phone link, measures the window here as on a settings page. */}
      <div className="@container flex flex-1 flex-col items-center justify-center px-4 py-10 sm:px-6">
        <div className="flex w-full max-w-sm flex-col gap-6">
          <Link
            to="/"
            className="-mx-1 flex items-center self-center rounded-md px-1 outline-none focus-visible:focus-ring pointer-coarse:min-h-11"
          >
            <Logo className="h-7" />
          </Link>
          <Outlet />
        </div>
      </div>
    </div>
  );
}
