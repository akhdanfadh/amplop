import { useCallback, useEffect, useRef, useState, type ReactElement } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import { useDeleteCurrentSession } from "@/api/generated/amplop";
import type { CurrentSession } from "@/api/generated/model";
import type { ApiError } from "@/api/transport";
import { SignedOutPage } from "@/components/signed-out-page";
import { Button } from "@/components/ui/button";
import { isSessionEnded, resetSession } from "@/api/session";
import { clearAccountData } from "@/api/account-data";
import { sessionMessage } from "@/features/identity/auth/session-error";
import { SetupDoneNotice } from "@/features/identity/setup/done-notice";
import { useSetupFlow } from "./setup";
import { adminSetupLead, cardSignOut, changeNotice, setUpName } from "./text";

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
  // Whether the card is still on the page, for answers that come later.
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const toSignIn = useCallback(() => {
    if (exit.current === "left") return;
    exit.current = "left";
    clearAccountData(client, "signed-out");
    void navigate({ to: "/sign-in", replace: true, ignoreBlocker: true });
  }, [client, navigate]);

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

  // A 401 from any request here: the session ended, e.g. its 15 minutes
  // ran out or another browser signed it out. The session-end rule opens
  // sign-in, which returns here; the card goes nowhere else. While a Sign
  // out waits, that rule leaves the page to it (watchSessionEnd), and so
  // does the card.
  const onError = useCallback((err: ApiError) => {
    if (isSessionEnded(err) && exit.current !== "signing-out") exit.current = "left";
  }, []);
  // The callbacks sit on the hook, not on mutate(), so they run even if
  // the card has gone when the answer comes.
  const signOut = useDeleteCurrentSession({
    mutation: {
      onMutate: () => {
        exit.current = "signing-out";
        return client.cancelQueries();
      },
      onSuccess: toSignIn,
      onError: (error) => {
        if (isSessionEnded(error)) toSignIn();
        else if (exit.current === "signing-out") exit.current = "staying";
      },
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

  // Turned on elsewhere, e.g. in another tab, or by a finish whose answer
  // was lost. The cached session still says it may only set it up, which
  // would send the app's guard straight back here, so what describes the
  // session is read afresh first. A card gone meanwhile goes nowhere.
  useEffect(() => {
    if (stage !== "done" || exit.current !== "staying") return;
    // Set before the reads, which change the stage and run this again.
    exit.current = "entering";
    void resetSession(client).then(() => {
      if (mounted.current) toSecurity();
    });
  }, [stage, client, toSecurity]);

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
          {/* The question is part of the button, which keeps room for its
              waiting words: beside it, that room would be a hole in the line. */}
          <Button
            type="button"
            variant="link"
            // 24 px for a mouse, the least WCAG 2.2 allows (2.5.8); a finger
            // gets the 44 px of any link on a line of its own.
            className="min-h-6 p-0 font-normal no-underline"
            // Pending, not disabled: it keeps focus, so a failed sign-out
            // can be tried again with Enter.
            isPending={signOut.isPending}
            working={cardSignOut.working}
            onPress={() => signOut.mutate()}
          >
            {/* One element, or the button's gap would replace the space. */}
            <span>
              <span className="text-muted-foreground">{cardSignOut.question}</span>{" "}
              <span className="underline group-hover/button:decoration-2">{cardSignOut.label}</span>
            </span>
          </Button>
          {signOut.error && !isSessionEnded(signOut.error) && (
            <p role="alert">{sessionMessage(signOut.error, "sign-out")}</p>
          )}
        </div>
      }
    >
      <SetupDoneNotice />
      {/* Not while a setup from another tab runs: the authenticator app
          must keep that one's entry. */}
      {canceled && isOff && <output>{changeNotice.canceled.text}</output>}
      {content}
    </SignedOutPage>
  );
}
