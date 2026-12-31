import { useEffect, useState, type ReactElement } from "react";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { useGetCurrentSession, useGetTOTPStatus } from "@/api/generated/amplop";
import { loadedFreshMs } from "@/api/cached-read";
import { useReadFailure } from "@/api/read-failure";
import { isSessionEnded } from "@/api/session";
import { LoadingLine } from "@/components/loading-line";
import { RefreshError } from "@/components/refresh-error";
import { useSignOut } from "@/features/identity/auth/use-sign-out";
import { EmailVerificationSection } from "@/features/identity/email-verification/section";
import { RestoreNoticeSection } from "@/features/identity/restore-notice/section";
import { SessionList } from "@/features/identity/sessions/list";
import { SettingsPage } from "@/components/settings-page";
import { securityName } from "./text";
import { TwoFactorSection } from "@/features/identity/totp/security-section";
import { changeNotice } from "@/features/identity/totp/text";

/**
 * Security's lead: what the page holds.
 */
const securityLead = "Your email address, two-factor authentication, and where you're signed in.";

/**
 * SecurityPage is the account's security settings: the email address and its
 * verification, two-factor authentication, which opens its own page, the signed-in
 * browsers, and, after a restore, the way back to what it says to check.
 */
export function SecurityPage(): ReactElement {
  const navigate = useNavigate();
  // What the two-factor page just changed, handed over in history state,
  // kept from the first render: the entry then loses it, so Back or a
  // reload does not report it again.
  const handedOver = useLocation({ select: (location) => location.state.twoFactorChange });
  const [change] = useState(handedOver);
  const twoFactor = useGetTOTPStatus({
    query: { networkMode: "always", staleTime: loadedFreshMs },
  });
  const nowOn = twoFactor.data && twoFactor.data.data.status === "on";
  // A notice the status read contradicts, e.g. "on" from another tab's
  // turn-off since, says nothing true.
  const notice =
    change && (nowOn === undefined || nowOn === (change === "on"))
      ? changeNotice[change]
      : undefined;
  const [sending, setSending] = useState(false);
  const signOut = useSignOut();
  const current = useGetCurrentSession({
    // Not beside a Sign out: a 401 then is left to that Sign out
    // (watchSessionEnd). While the session was never read, no section shows, so
    // SessionList can't find out that it has ended: as a Sign out fails, this
    // read, switched on again, does.
    query: { enabled: !signOut.isPending, networkMode: "always" },
  });
  const failure = useReadFailure(current);

  useEffect(() => {
    if (!handedOver) return;
    void navigate({
      to: "/settings/security",
      replace: true,
      state: (state) => ({ ...state, twoFactorChange: undefined }),
    });
  }, [handedOver, navigate]);

  return (
    <SettingsPage
      title={securityName}
      lead={securityLead}
      notice={notice?.text}
      noticeTone={notice?.tone}
    >
      {/* Only a first check says so, and not above its own failure while Try
          again runs: DESIGN.md has background re-reads show nothing, and the text
          would push the page down and back. */}
      {current.isFetching && !current.data && (!failure.error || isSessionEnded(failure.error)) && (
        <div className="py-6 text-sm">
          <LoadingLine>Checking if you're signed in...</LoadingLine>
        </div>
      )}
      <RefreshError message="Couldn't check if you're signed in." failure={failure} />
      {current.data && (
        <>
          <EmailVerificationSection
            key={current.data.data.email}
            email={current.data.data.email}
            verified={current.data.data.emailVerified}
            signingOut={signOut.isPending}
            onWritingChange={setSending}
          />
          <TwoFactorSection role={current.data.data.role} />
          <SessionList
            signOut={signOut}
            sending={sending}
            verified={current.data.data.emailVerified}
          />
          {current.data.data.restoreNotice?.dismissedAt && (
            <RestoreNoticeSection notice={current.data.data.restoreNotice} />
          )}
        </>
      )}
    </SettingsPage>
  );
}
