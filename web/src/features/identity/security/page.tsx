import { useEffect, useState, type ReactElement } from "react";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { useGetCurrentSession, useGetTOTPStatus } from "@/api/generated/amplop";
import { useReadFailure } from "@/api/read-failure";
import { isSessionEnded } from "@/api/session";
import { RefreshError } from "@/components/refresh-error";
import { Button } from "@/components/ui/button";
import { SignOutError } from "@/features/identity/auth/sign-out-error";
import { useSignOut } from "@/features/identity/auth/use-sign-out";
import { EmailVerificationSection } from "@/features/identity/email-verification/section";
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
 * verification, two-factor authentication, which opens its own page, and
 * the signed-in browsers.
 */
export function SecurityPage(): ReactElement {
  const navigate = useNavigate();
  // What the two-factor page just changed, handed over in history state,
  // kept from the first render: the entry then loses it, so Back or a
  // reload does not report it again.
  const handedOver = useLocation({ select: (location) => location.state.twoFactorChange });
  const [change] = useState(handedOver);
  const twoFactor = useGetTOTPStatus({ query: { networkMode: "always" } });
  const nowOn = twoFactor.data && twoFactor.data.data.status === "on";
  // A notice the status read contradicts, e.g. "on" from another tab's
  // turn-off since, says nothing true.
  const notice =
    change && (nowOn === undefined || nowOn === (change === "on"))
      ? changeNotice[change]
      : undefined;
  const [ending, setEnding] = useState(false);
  const [sending, setSending] = useState(false);
  const signOut = useSignOut();
  const current = useGetCurrentSession({
    query: { enabled: !signOut.isPending, networkMode: "always" },
  });
  const failure = useReadFailure(current);
  const ready = current.isSuccess && !current.isFetching && !current.isPaused;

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
        <output className="block py-6">Checking if you&apos;re signed in...</output>
      )}
      <RefreshError message="Couldn't check if you're signed in." failure={failure} />
      {current.data && (
        <>
          <EmailVerificationSection
            key={current.data.data.email}
            email={current.data.data.email}
            verified={current.data.data.emailVerified}
            locked={!ready || signOut.isPending}
            onWritingChange={setSending}
          />
          <TwoFactorSection />
          <SessionList
            locked={!ready || signOut.isPending}
            paused={signOut.isPending}
            onWritingChange={setEnding}
          >
            <Button
              type="button"
              variant="outline"
              isDisabled={!ready || ending || sending}
              isPending={signOut.isPending}
              working="Signing out..."
              onPress={() => void signOut.press()}
            >
              Sign out of this browser
            </Button>
            <SignOutError failure={signOut.failure} />
            {signOut.question}
          </SessionList>
        </>
      )}
    </SettingsPage>
  );
}
