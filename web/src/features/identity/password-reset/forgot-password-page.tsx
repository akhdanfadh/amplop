import { useState, type ReactElement } from "react";
import { Link } from "@tanstack/react-router";
import { useRequestPasswordResetLink } from "@/api/generated/amplop";
import { NewPasswordResetRequest } from "@/api/generated/model";
import { emailAddress } from "@/api/validation";
import { AskForLinkForm } from "@/features/identity/ask-for-link/form";
import { requested, requestErrorMessage } from "./text";
import { signInAsked } from "@/features/identity/auth/search";
import { cn } from "@/lib/cn";
import { lineLinkClass } from "@/components/link-style";
import { SignedOutPage } from "@/components/signed-out-page";
import { Button } from "@/components/ui/button";

const RequestSchema = NewPasswordResetRequest.extend({
  email: emailAddress(NewPasswordResetRequest.shape.email),
});

/**
 * What the page shows: the form, first or again, or the answer for an
 * address.
 */
type Shown =
  | { step: "form"; email: string; shown: "first" | "again" }
  | { step: "sent"; email: string };

export function ForgotPasswordPage(): ReactElement {
  const [shown, setShown] = useState<Shown>({ step: "form", email: "", shown: "first" });
  const ask = useRequestPasswordResetLink({ mutation: { gcTime: 0 } });
  const back = (
    // On a line of its own, so 44 px tall (lineLinkClass).
    <Link {...signInAsked} className={cn(lineLinkClass, "self-center text-sm")}>
      Back to sign in
    </Link>
  );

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
        <p>{requested.limit}</p>
        <Button
          variant="outline"
          onPress={() => setShown({ step: "form", email: shown.email, shown: "again" })}
        >
          Use a different email address
        </Button>
      </SignedOutPage>
    );
  }

  return (
    <SignedOutPage
      title="Reset your password"
      lead="Enter the email address you sign in with."
      step="form"
      after={back}
    >
      <AskForLinkForm
        ask={ask}
        schema={RequestSchema}
        errorMessage={requestErrorMessage}
        label="Ask for a reset link"
        action="Send reset link"
        autoComplete="username"
        email={shown.email}
        shown={shown.shown}
        onSent={(email) => setShown({ step: "sent", email })}
      />
    </SignedOutPage>
  );
}
