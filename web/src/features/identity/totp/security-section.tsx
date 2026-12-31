import type { ReactElement } from "react";
import { Link } from "@tanstack/react-router";
import { ShieldCheckIcon, ShieldOffIcon } from "lucide-react";
import { useGetTOTPStatus } from "@/api/generated/amplop";
import type { CurrentSession } from "@/api/generated/model";
import { loadedFreshMs } from "@/api/cached-read";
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
  turnOnName,
  statusReadFailed,
  twoFactorAbout,
  twoFactorTitle,
  withoutTwoFactor,
} from "./text";

/**
 * TwoFactorBadge is the status badge for whether two-factor authentication is
 * on.
 */
export function TwoFactorBadge({ on }: { on: boolean }): ReactElement {
  return on ? (
    <StatusBadge tone="success" icon={ShieldCheckIcon}>
      On
    </StatusBadge>
  ) : (
    <StatusBadge tone="neutral" icon={ShieldOffIcon}>
      Off
    </StatusBadge>
  );
}

/**
 * TwoFactorSection is Security's two-factor row: on, with the backup codes
 * left and a way to manage it, or off, with what that risks for a member with
 * role and a way to set it up. An unfinished setup counts as off: setting up
 * continues it in the browser that started it, and starts a new one in any
 * other. The setup and the changes happen on the two-factor page.
 */
export function TwoFactorSection({ role }: { role: CurrentSession["role"] }): ReactElement {
  const status = useGetTOTPStatus({
    query: { networkMode: "always", staleTime: loadedFreshMs },
  });
  const failure = useReadFailure(status);
  const current = status.data?.data;
  const on = current?.status === "on";
  // An ended session, which the session-end rule answers (watchSessionEnd).
  const ended = isSessionEnded(failure.error);

  return (
    <SettingsSection title={twoFactorTitle} about={twoFactorAbout}>
      {/* Only a read with nothing to show says so (StatusPlaceholder), and not
          beside its failure, but for an ended session's, which shows nothing
          here: background re-reads show nothing. */}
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
            Manage two-factor authentication
          </Link>
        </>
      )}
      {current && !on && (
        <>
          <TwoFactorBadge on={false} />
          <p className="text-muted-foreground">{withoutTwoFactor(role)}</p>
          <Link
            to="/settings/security/two-factor"
            className={buttonVariants({ variant: "default" })}
          >
            {turnOnName}
          </Link>
        </>
      )}
    </SettingsSection>
  );
}

/**
 * StatusPlaceholder stands for the badge, its sentence, and the button while the
 * status is read with nothing to show: after the route's read of it failed,
 * after an ended session, or as a setup that finished after its member left it
 * drops the old status (resetSession). It tells a screen reader so.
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
