import { useId, type ReactElement, type ReactNode } from "react";
import { Link, useLocation } from "@tanstack/react-router";
import { LogOutIcon } from "lucide-react";
import { ConditionBanner } from "./banner";
import { textLinkClass } from "./link-style";
import { useKeptSignedOut } from "@/api/session-end";

/**
 * The banner's landmark name.
 */
export const signedOutLabel = "Signed out";

/**
 * focusSignIn answers a press that can't work on a page kept signed out: it
 * focuses the banner's link, which is the next step and has the banner's
 * sentence, which says why, as its description.
 */
export function focusSignIn(): void {
  // Always with a ring, also after a click: the ring is the answer to it.
  document
    .querySelector<HTMLElement>("[data-slot=signed-out-banner] a")
    ?.focus({ focusVisible: true });
}

/**
 * SignInAgain links to sign-in from a page whose session ended, with
 * children as its words: sign-in says the session ended and returns to
 * this page afterwards. A leave warning on the page asks first. describedBy
 * is the id of what a screen reader reads after the words.
 */
export function SignInAgain({
  className,
  describedBy,
  children,
}: {
  className?: string;
  describedBy?: string;
  children: ReactNode;
}): ReactElement {
  const href = useLocation({ select: (location) => location.href });
  return (
    <Link
      to="/sign-in"
      search={{ redirect: href }}
      state={{ sessionEnded: true }}
      replace
      // Sign-in's code comes while amplop can still be reached: without it, a
      // Sign out from this page opens the browser's error page once offline.
      preload="render"
      className={className}
      aria-describedby={describedBy}
    >
      {children}
    </Link>
  );
}

/**
 * SessionEndedBanner says, while the session has ended on a page that
 * keeps work to copy (watchSessionEnd), that nothing here can be saved, with
 * a link to sign in again, and nothing otherwise. place says where it
 * stands: "frame" above the page, where the frame's other banners are, or
 * "window" in the compose window, which shows it while it covers the page
 * and the frame's is hidden under it; exactly one shows at a time.
 * covering says whether the compose window covers the page now.
 */
export function SessionEndedBanner({
  place,
  covering,
}: {
  place: "frame" | "window";
  covering: boolean;
}): ReactElement {
  const ended = useKeptSignedOut();
  const sentence = useId();

  return (
    <ConditionBanner tone="warning" label={signedOutLabel} icon={LogOutIcon}>
      {ended && covering === (place === "window") && (
        <span id={sentence} data-slot="signed-out-banner">
          You&apos;re signed out, so changes here can&apos;t be saved. Copy what you need, then{" "}
          <SignInAgain className={textLinkClass} describedBy={sentence}>
            sign in
          </SignInAgain>
          .
        </span>
      )}
    </ConditionBanner>
  );
}
