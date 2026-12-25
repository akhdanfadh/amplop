import type { ReactElement } from "react";
import { Link } from "@tanstack/react-router";
import { ShieldCheckIcon } from "lucide-react";
import { useGetTOTPStatus } from "@/api/generated/amplop";
import { userMessage } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import { cn } from "@/lib/cn";
import { ReadError } from "@/components/read-error";
import { StatusBadge } from "@/components/status-badge";
import { buttonVariants } from "@/components/ui/button";
import { isSessionEnded } from "@/api/session";
import { SettingsSection } from "@/components/settings-page";
import {
  checkingStatus,
  codesLeft,
  manageLink,
  offState,
  onBadge,
  setUpName,
  statusReadFailed,
  twoFactorAbout,
  twoFactorTitle,
} from "./text";

/**
 * TwoFactorBadge is the status badge for two-factor authentication on.
 */
export function TwoFactorBadge(): ReactElement {
  return (
    <StatusBadge tone="success" icon={ShieldCheckIcon}>
      {onBadge}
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
    <SettingsSection
      title={twoFactorTitle}
      about={twoFactorAbout}
      aside={on ? <TwoFactorBadge /> : undefined}
    >
      {/* Only a first read says so, or one after an ended session, whose
          failure shows nothing here: background re-reads show nothing. */}
      {!current && status.isFetching && (!failure.error || ended) && (
        <output>{checkingStatus}</output>
      )}
      {/* A failed refresh keeps the last state shown and says it may be old. */}
      {failure.error && !ended && (
        <ReadError
          message={`${statusReadFailed} ${userMessage(failure.error)}`}
          failure={failure}
        />
      )}
      {current && on && (
        <>
          <p>{codesLeft(current)}</p>
          <Link
            to="/settings/security/two-factor"
            className={cn(buttonVariants({ variant: "outline" }), "whitespace-normal")}
          >
            {manageLink}
          </Link>
        </>
      )}
      {current && !on && (
        <>
          <p>{offState}</p>
          <Link
            to="/settings/security/two-factor"
            className={cn(buttonVariants({ variant: "default" }), "whitespace-normal")}
          >
            {setUpName}
          </Link>
        </>
      )}
    </SettingsSection>
  );
}
