import { useCallback, useEffect, useRef, useState, type ReactElement } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import type { CurrentSession } from "@/api/generated/model";
import type { ApiError } from "@/api/transport";
import { ResultLine } from "@/components/result-line";
import { SignedOutPage } from "@/components/signed-out-page";
import { Button } from "@/components/ui/button";
import { isSessionEnded, resetSession } from "@/api/session";
import { SignOutError } from "@/features/identity/auth/sign-out-error";
import type { SignOutFailure } from "@/features/identity/auth/text";
import { showSignOutFailed, useSignOut } from "@/features/identity/auth/use-sign-out";
import { SetupDoneNotice } from "@/features/identity/setup/done-notice";
import { useMounted } from "@/hooks/use-mounted";
import { useSetupFlow } from "./setup";
import { changeNotice, setUpName } from "./text";

/**
 * The card's lead, for an administrator whose session may do nothing else
 * until two-factor authentication is on.
 */
const adminSetupLead =
  "Administrators sign in with a code from an authenticator app as well as a password.";

/**
 * TwoFactorSetupPage is the setup's steps in a card, with a way to sign out
 * instead; session is the signed-in member's. Finishing, here or elsewhere,
 * opens Security, which says two-factor is on.
 */
export function TwoFactorSetupPage({ session }: { session: CurrentSession }): ReactElement {
  const client = useQueryClient();
  const navigate = useNavigate();
  const [canceled, setCanceled] = useState(false);
  // Where the card is going: nowhere yet, into the app once the account is
  // read afresh, signing out, or gone. Sign out, once pressed, wins over a
  // finish seen meanwhile, and the card leaves once, so a later answer
  // cannot send it elsewhere.
  const exit = useRef<"staying" | "entering" | "signing-out" | "left">("staying");
  const onPage = useMounted();

  const toSecurity = useCallback(() => {
    if (exit.current !== "staying" && exit.current !== "entering") return;
    exit.current = "left";
    void navigate({
      to: "/settings/security",
      state: { twoFactorChange: "on" },
      replace: true,
      ignoreBlocker: true,
    });
  }, [navigate]);

  // amplop's own 401 to any request here: the session ended, e.g. its 15
  // minutes ran out or another browser signed it out. The session-end rule opens
  // sign-in, which returns here; the card goes nowhere else. While a Sign
  // out waits, that rule leaves the page to it (watchSessionEnd), and so
  // does the card.
  const onError = useCallback((err: ApiError) => {
    if (isSessionEnded(err) && exit.current !== "signing-out") exit.current = "left";
  }, []);
  const signOut = useSignOut({
    onStart: () => {
      exit.current = "signing-out";
    },
    onStayed: () => {
      exit.current = "staying";
    },
    onFailed: () => {
      exit.current = "staying";
    },
  });

  const { stage, content, isOff } = useSetupFlow({
    email: session.email,
    onError,
    onFinished: toSecurity,
    onCanceled: () => setCanceled(true),
  });
  // A setup shown after a cancel, started here or in another tab, makes the
  // cancel old news. Set while rendering, as React's "Adjusting some state
  // when a prop changes" does.
  if (canceled && (stage === "qr" || stage === "codes")) setCanceled(false);
  // The failed Sign out the toast says, over Security, where the card goes once
  // two-factor is on. Kept, since the reads before it leaves change the stage
  // again, and the card would then say it too.
  const [toasted, setToasted] = useState<SignOutFailure>();
  if (stage === "done" && signOut.failure !== toasted) setToasted(signOut.failure);

  // Turned on elsewhere, e.g. in another tab, or by a finish whose answer
  // was lost. The cached session still says it may only set it up, which
  // would send the app's guard straight back here, so what describes the
  // session is read afresh first. A card gone meanwhile goes nowhere.
  // Run again also as a Sign out ends: onStayed and onFailed only set a ref,
  // which draws nothing.
  useEffect(() => {
    if (stage !== "done" || exit.current !== "staying") return;
    if (signOut.failure) showSignOutFailed(signOut.failure);
    // Set before the reads, which change the stage and run this again.
    exit.current = "entering";
    void resetSession(client).then(() => {
      if (onPage()) toSecurity();
    });
  }, [stage, signOut.isPending, signOut.failure, client, toSecurity, onPage]);

  return (
    <SignedOutPage
      // A non-breaking hyphen keeps "two-factor" whole where the title
      // wraps in the narrow card.
      title={setUpName.replace("-", "\u2011")}
      // The account signed in, which Sign out under the card ends.
      address={session.email}
      lead={adminSetupLead}
      step={stage}
      after={
        <div className="flex flex-col items-center gap-2 text-center text-sm text-muted-foreground">
          {/* The question is part of the button, so the whole line gives way to
              what the button says while it waits. */}
          <Button
            type="button"
            variant="link"
            // 24 px for a mouse, the least WCAG 2.2 allows (2.5.8); a finger
            // gets the 44 px of any link on a line of its own.
            className="min-h-6 p-0 font-normal no-underline"
            // Pending, not disabled: it keeps focus, so a failed sign-out
            // can be tried again with Enter.
            isPending={signOut.isPending}
            working="Signing out..."
            onPress={() => void signOut.press()}
          >
            {/* One element, or the button's gap would replace the space. */}
            <span>
              <span className="text-muted-foreground">Not now?</span>{" "}
              <span className="underline group-hover/button:decoration-2">Sign out</span>
            </span>
          </Button>
          <SignOutError failure={signOut.failure === toasted ? undefined : signOut.failure} />
          {signOut.question}
        </div>
      }
    >
      <SetupDoneNotice />
      {/* Not while a setup from another tab runs: the authenticator app
          must keep that one's entry. */}
      <ResultLine tone={changeNotice.canceled.tone}>
        {canceled && isOff && changeNotice.canceled.text}
      </ResultLine>
      {content}
    </SignedOutPage>
  );
}
