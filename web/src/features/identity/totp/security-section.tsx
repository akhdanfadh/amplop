import type { ReactElement } from "react";
import { Link } from "@tanstack/react-router";
import { ShieldCheckIcon, ShieldOffIcon } from "lucide-react";
import { useGetTOTPStatus } from "@/api/generated/amplop";
import { userMessage } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import { ReadError } from "@/components/read-error";
import { StatusBadge } from "@/components/status-badge";
import { buttonVariants } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { isSessionEnded } from "@/api/session";
import { SettingsSection } from "@/components/settings-page";
import {
  checkingStatus,
  codesLeft,
  manageLink,
  offBadge,
  offState,
  onBadge,
  setUpName,
  statusReadFailed,
  twoFactorAbout,
  twoFactorTitle,
} from "./text";

/**
 * TwoFactorBadge is the status badge for whether two-factor authentication is
 * on.
 */
export function TwoFactorBadge({ on }: { on: boolean }): ReactElement {
  return on ? (
    <StatusBadge tone="success" icon={ShieldCheckIcon}>
      {onBadge}
    </StatusBadge>
  ) : (
    <StatusBadge tone="neutral" icon={ShieldOffIcon}>
      {offBadge}
    </StatusBadge>
  );
}

/**
 * TwoFactorSection is Security's two-factor row: on, with the backup codes
 * left and a way to manage it, or off, with a way to set it up. An
 * unfinished setup counts as off: setting up continues it in the browser
 * that started it, and starts a new one in any other. The setup and the
 * changes happen on the two-factor page.
 */
export function TwoFactorSection(): ReactElement {
  const status = useGetTOTPStatus({ query: { networkMode: "always" } });
  const failure = useReadFailure(status);
  const current = status.data?.data;
  const on = current?.status === "on";
  // An ended session, which the session-end rule answers (watchSessionEnd).
  const ended = isSessionEnded(failure.error);

  return (
    <SettingsSection title={twoFactorTitle} about={twoFactorAbout}>
      {/* Only a first read says so, or one after an ended session, whose
          failure shows nothing here: background re-reads show nothing. */}
      {!current && status.isFetching && (!failure.error || ended) && <StatusPlaceholder />}
      {/* A failed refresh keeps the last state shown and says it may be old. */}
      {failure.error && !ended && (
        <ReadError
          message={`${statusReadFailed} ${userMessage(failure.error)}`}
          failure={failure}
        />
      )}
      {current && on && (
        <>
          <TwoFactorBadge on />
          <p className="text-muted-foreground">{codesLeft(current)}</p>
          <Link
            to="/settings/security/two-factor"
            className={buttonVariants({ variant: "outline" })}
          >
            {manageLink}
          </Link>
        </>
      )}
      {current && !on && (
        <>
          <TwoFactorBadge on={false} />
          <p className="text-muted-foreground">{offState}</p>
          <Link
            to="/settings/security/two-factor"
            className={buttonVariants({ variant: "default" })}
          >
            {setUpName}
          </Link>
        </>
      )}
    </SettingsSection>
  );
}

/**
 * StatusPlaceholder stands for the badge, its sentence, and the button while the
 * status is read for the first time, and tells a screen reader so. On and off
 * have the same shape.
 */
function StatusPlaceholder(): ReactElement {
  return (
    <>
      <output className="sr-only">{checkingStatus}</output>
      <div aria-hidden="true" className="flex w-full pending-delay flex-col gap-4">
        <Skeleton className="h-5 w-12 rounded-4xl" />
        <div className="flex h-5 items-center">
          <Skeleton className="h-3 w-64 max-w-full" />
        </div>
        <Skeleton className="h-9 w-60 max-w-full pointer-coarse:h-11" />
      </div>
    </>
  );
}
