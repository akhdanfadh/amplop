import { createContext, type ReactElement, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { Logo } from "@/components/logo";
import { cn } from "@/lib/cn";

const logoBoxClass = "-mx-1 flex items-center self-center px-1";

/**
 * InsideLayout is true inside the signed-out layout or the app's frame, which
 * draw amplop around their pages, the banners above them.
 */
export const InsideLayout = createContext(false);

/**
 * SignedOutLayout is the look of a signed-out page: banners at the top, then
 * the logo over one column centred both ways on the muted surface, for
 * children, a SignedOutPage. logoLinks says whether the logo links to the
 * start page. It does not where the page asked for could not open: a press
 * would leave the address the member asked for.
 */
export function SignedOutLayout({
  logoLinks,
  banners,
  children,
}: {
  logoLinks: boolean;
  banners?: ReactNode;
  children: ReactNode;
}): ReactElement {
  return (
    <div className="flex min-h-svh flex-1 flex-col bg-muted">
      {banners}
      {/* A container, so content laid out by its width, e.g. the setup's
          phone link, measures the window here as on a settings page. */}
      <div className="@container flex flex-1 flex-col items-center justify-center px-4 py-10 sm:px-6">
        <div className="flex w-full max-w-sm flex-col gap-6">
          {logoLinks ? (
            <Link
              to="/"
              className={cn(
                logoBoxClass,
                "rounded-md outline-none focus-visible:focus-ring pointer-coarse:min-h-11",
              )}
            >
              <Logo className="h-7" />
            </Link>
          ) : (
            <div className={logoBoxClass}>
              <Logo className="h-7" />
            </div>
          )}
          <InsideLayout value={true}>{children}</InsideLayout>
        </div>
      </div>
    </div>
  );
}
