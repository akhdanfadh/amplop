import { useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link, useLocation, useNavigate } from "@tanstack/react-router";
import { useGetRegistration } from "@/api/generated/amplop";
import { SignInForm } from "./sign-in-form";
import { userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { Button } from "@/components/ui/button";
import { CodeForm } from "./code-form";
import { SetupDoneNotice } from "@/features/identity/setup/done-notice";
import { clearAccountData } from "@/api/account-data";
import { textLinkClass } from "@/components/link-style";
import { Address } from "@/components/address";
import { SignedOutPage } from "@/components/signed-out-page";

const noticeId = "sign-in-notice";

/**
 * SignInPage is sign-in: the password step, then the code step for an
 * account with two-factor authentication. redirect is the address to open
 * afterwards, a path on this site that signInSearch has already checked,
 * or none for the start page.
 */
export function SignInPage({ redirect }: { redirect: string | undefined }): ReactElement {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const [step, setStep] = useState<"password" | "code" | "ended">("password");
  // The address the password step took, for the code step and for the form shown
  // again after it.
  const [address, setAddress] = useState("");
  // Whether the form is there for the first time, or again after the code step.
  const [shown, setShown] = useState<"first" | "again">("first");
  // Why the code step ended the attempt, for its end screen.
  const [ended, setEnded] = useState<ApiError>();
  // Set by /register/complete and /reset-password, which create no session.
  const registeredEmail = useLocation({ select: (location) => location.state.registeredEmail });
  const resetEmail = useLocation({ select: (location) => location.state.passwordResetEmail });
  // Set by a signed-in page whose session ended (watchSessionEnd).
  const sessionEnded = useLocation({ select: (location) => location.state.sessionEnded });
  // A failed read hides the link: sign-in matters more than registering.
  const registration = useGetRegistration();
  const canRegister = step === "password" && registration.data?.data.open;
  // Naming the email confirms which account the page before changed.
  const notice =
    step !== "password"
      ? undefined
      : registeredEmail
        ? { address: registeredEmail, done: "Your account is created." }
        : resetEmail
          ? { address: resetEmail, done: "Your password is changed." }
          : undefined;
  const saysEnded = step === "password" && !notice && sessionEnded === true;

  function restart(): void {
    setEnded(undefined);
    setShown("again");
    setStep("password");
  }

  function finishSignIn(): Promise<void> {
    clearAccountData(queryClient);
    // Back to the page that sent the member here, else the start.
    return navigate({ href: redirect ?? "/", replace: true });
  }

  // The attempt ended (expired, used, or the account deactivated): only
  // starting again can continue (DESIGN.md "Outcome screens").
  if (step === "ended" && ended)
    return (
      <SignedOutPage title="This sign-in has ended" step="ended">
        <p>{userMessage(ended)}</p>
        <Button className="whitespace-normal" onPress={restart}>
          Start sign-in again
        </Button>
      </SignedOutPage>
    );

  return (
    <SignedOutPage
      title={step === "code" ? "Verify your sign-in" : "Sign in to amplop"}
      // The code step's instruction is its field's description: the field
      // takes focus there (DESIGN.md "Focus").
      lead={step === "code" ? undefined : "Use your email address and password."}
      step={step}
      // The title takes focus, so it reads the notice too.
      describedBy={notice || saysEnded ? noticeId : undefined}
      after={
        canRegister && (
          <p className="text-center text-sm text-muted-foreground">
            No account yet?{" "}
            <Link to="/register" className={textLinkClass}>
              Create an account
            </Link>
          </p>
        )
      }
    >
      <SetupDoneNotice />
      {saysEnded && <p id={noticeId}>You&apos;ve been signed out. Sign in to continue.</p>}
      {notice && (
        <p id={noticeId}>
          {/* The address the page before changed, on a line of its own. */}
          <span className="block font-medium">
            <Address email={notice.address} />
          </span>
          {notice.done} Sign in with your new password.
        </p>
      )}
      {step === "code" ? (
        <CodeForm
          address={address}
          onDone={finishSignIn}
          onEnded={(err) => {
            setEnded(err);
            setStep("ended");
          }}
          onRestart={restart}
        />
      ) : (
        <SignInForm
          // Again, what was typed last wins over the address of a notice.
          email={shown === "again" ? address : (registeredEmail ?? resetEmail)}
          shown={shown}
          onDone={finishSignIn}
          onCodeRequired={(typed) => {
            setAddress(typed);
            setStep("code");
          }}
        />
      )}
    </SignedOutPage>
  );
}
