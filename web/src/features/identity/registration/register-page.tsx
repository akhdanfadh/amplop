import { useState, type ReactElement } from "react";
import { Link } from "@tanstack/react-router";
import { useGetRegistration } from "@/api/generated/amplop";
import { signInAsked } from "@/features/identity/auth/search";
import { userMessage } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import { RetryButton } from "@/components/retry-button";
import { RequestError } from "@/components/request-error";
import { textLinkClass } from "@/components/link-style";
import { SignedOutPage } from "@/components/signed-out-page";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { RequestForm } from "./request-form";
import { requested } from "./visitor-text";

/**
 * What the page shows once registration is open: the form, first or
 * again, or the answer for an address.
 */
type Shown =
  | { step: "form"; email: string; shown: "first" | "again" }
  | { step: "sent"; email: string };

export function RegisterPage(): ReactElement {
  // Offline still asks, so the page never waits without saying why.
  const availability = useGetRegistration({ query: { networkMode: "always" } });
  const open = availability.data?.data.open;
  const failure = useReadFailure(availability);
  const [shown, setShown] = useState<Shown>({ step: "form", email: "", shown: "first" });
  const signIn = (
    <p className="text-center text-sm text-muted-foreground">
      Already have an account?{" "}
      <Link {...signInAsked} className={textLinkClass}>
        Sign in
      </Link>
    </p>
  );

  if (failure.error && !availability.data)
    return (
      <SignedOutPage
        title="Couldn't check registration"
        lead="amplop couldn't tell whether registration is open."
        step="failed"
        after={signIn}
      >
        {/* The way on, so primary; the error and its reference follow, as
            under a form's button. */}
        <RetryButton variant="default" retrying={failure.retrying} onRetry={failure.retry} />
        <RequestError
          errors={[{ message: userMessage(failure.error) }]}
          requestId={failure.error.requestId}
        />
      </SignedOutPage>
    );

  // Paused reads as closed: no visitor can ask for a link until it resumes.
  if (open === false)
    return (
      <SignedOutPage
        title="Registration is closed"
        lead="This amplop isn't accepting new accounts right now."
        step="closed"
        after={signIn}
      />
    );

  if (open && shown.step === "sent") {
    return (
      <SignedOutPage
        title="Check your email"
        address={shown.email}
        lead={requested.lead}
        step="sent"
        after={signIn}
      >
        <p>{requested.body}</p>
        <p>{requested.limit}</p>
        <Button
          variant="outline"
          className="whitespace-normal"
          onPress={() => setShown({ step: "form", email: shown.email, shown: "again" })}
        >
          Use a different email address
        </Button>
      </SignedOutPage>
    );
  }

  return (
    <SignedOutPage
      title="Create an account"
      lead="We'll email you a link to choose your password."
      step={open ? "form" : "checking"}
      after={signIn}
    >
      {open ? (
        <RequestForm
          email={shown.email}
          shown={shown.step === "form" ? shown.shown : "first"}
          onSent={(email) => setShown({ step: "sent", email })}
        />
      ) : (
        // Shown after 300 ms, so a quick check shows nothing
        // (pending-delay).
        <output className="flex pending-delay items-center gap-2 text-muted-foreground">
          <Spinner />
          Checking whether registration is open...
        </output>
      )}
    </SignedOutPage>
  );
}
