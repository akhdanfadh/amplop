import { useState, type ReactElement } from "react";
import { Link, useLocation } from "@tanstack/react-router";
import { useGetMaintenance, useRequestPasswordResetLink } from "@/api/generated/amplop";
import { NewPasswordResetRequest } from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import { emailAddress } from "@/api/validation";
import { AskForLinkForm, type AskForLinkShown } from "@/features/identity/ask-for-link/form";
import { signInAsked } from "@/features/identity/auth/search";
import { cn } from "@/lib/cn";
import { lineLinkClass } from "@/components/link-style";
import { SignedOutPage } from "@/components/signed-out-page";
import { LoadingLine } from "@/components/loading-line";
import { Button } from "@/components/ui/button";

const RequestSchema = NewPasswordResetRequest.extend({
  email: emailAddress(NewPasswordResetRequest.shape.email),
});

/**
 * requested is the answer to every accepted request for a reset link: a
 * lead under "Check your email" and the address, and what to expect.
 */
const requested = {
  // The API answers before it looks up the address, the same for every
  // address, so this says only what happens if the address can reset.
  lead: "If this is the verified address of an active account, a reset link is on its way.",
  body: "It can take a few minutes to arrive and expires in 1 hour. If nothing arrives, check your spam folder, then ask again.",
  // AskForLinkShown says when this shows, and why it says "a day".
  limit:
    "amplop sends only a few links a day to one address. If you've already asked several times, wait a day or ask your administrator.",
};

/**
 * What the form says to someone whose password sign-in refused as expired.
 */
const expiredPasswordLead =
  "Your password no longer works, because amplop was restored from a backup. amplop can email you a link to choose a new one.";

export function ForgotPasswordPage(): ReactElement {
  // Set by sign-in, for a password that has expired.
  const expiredEmail = useLocation({ select: (location) => location.state.passwordExpiredEmail });
  // Set by sign-in's "Forgot password?", which gives no reason to show.
  const typedEmail = useLocation({ select: (location) => location.state.forgotPasswordEmail });
  const [shown, setShown] = useState<AskForLinkShown>({
    step: "form",
    email: expiredEmail ?? typedEmail ?? "",
    turn: "first",
  });
  const ask = useRequestPasswordResetLink({ mutation: { gcTime: 0 } });
  // Offline still asks, so the page never waits without saying why.
  const maintenance = useGetMaintenance({ query: { networkMode: "always" } });
  const underMaintenance = maintenance.data?.data.underMaintenance;
  // A failed read is kept while the state is read again, so the form stays,
  // with what was typed into it.
  const failure = useReadFailure(maintenance);
  const checking = underMaintenance === undefined && !failure.error;
  const back = (
    // On a line of its own, so 44 px tall (lineLinkClass).
    <Link {...signInAsked} className={cn(lineLinkClass, "self-center text-sm")}>
      Back to sign in
    </Link>
  );

  // Said before anyone types. A failed read shows the form, whose refusal then
  // says it. The answer to a request already sent stays.
  if (underMaintenance && shown.step !== "sent") {
    return (
      <SignedOutPage
        title="Password resets are off during maintenance"
        lead="Try again later."
        step="maintenance"
        after={back}
      >
        <p>
          If you&apos;re an administrator and can&apos;t sign in, see &quot;Administrator
          recovery&quot; in amplop&apos;s self-hosting guide.
        </p>
      </SignedOutPage>
    );
  }

  if (shown.step === "sent") {
    return (
      <SignedOutPage
        title="Check your email"
        address={shown.email}
        lead={requested.lead}
        step="sent"
        after={back}
      >
        <p>{requested.body}</p>
        {shown.turn === "again" && <p>{requested.limit}</p>}
        <Button
          variant="outline"
          onPress={() => setShown({ step: "form", email: shown.email, turn: "again" })}
        >
          Ask again or change the address
        </Button>
      </SignedOutPage>
    );
  }

  return (
    <SignedOutPage
      title="Reset your password"
      lead={
        // The reason is the first address's, not another one's typed later.
        expiredEmail && shown.turn === "first"
          ? expiredPasswordLead
          : "Enter the email address you sign in with."
      }
      step={checking ? "checking" : "form"}
      after={back}
    >
      {checking ? (
        <LoadingLine>Checking whether password resets are on...</LoadingLine>
      ) : (
        <AskForLinkForm
          ask={ask}
          schema={RequestSchema}
          errorMessage={(err) =>
            failureMessage(
              err,
              // Asking again is safe: earlier links keep working, and the
              // limits bound how many arrive.
              "The email might not have been sent. If nothing arrives in a few minutes, try again.",
            )
          }
          label="Ask for a reset link"
          action="Send reset link"
          autoComplete="username"
          email={shown.email}
          turn={shown.turn}
          onSent={(email) => setShown({ step: "sent", email, turn: shown.turn })}
        />
      )}
    </SignedOutPage>
  );
}
