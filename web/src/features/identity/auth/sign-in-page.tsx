import { useState, type ReactElement } from "react";
import { Link, useLocation, useNavigate } from "@tanstack/react-router";
import { useGetMaintenance, useGetRegistration } from "@/api/generated/amplop";
import { SignInForm } from "./sign-in-form";
import { userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { Button } from "@/components/ui/button";
import { CodeForm } from "./code-form";
import { SetupDoneNotice } from "@/features/identity/setup/done-notice";
import { textLinkClass } from "@/components/link-style";
import { NoticeBox } from "@/components/notice-box";
import { SignedOutPage } from "@/components/signed-out-page";

const noticeId = "sign-in-notice";
const maintenanceId = "sign-in-maintenance";

/**
 * SignInPage is sign-in: the password step, then the code step for an
 * account with two-factor authentication. redirect is the address to open
 * afterwards, a path on this site that signInSearch has already checked,
 * or none for the start page.
 */
export function SignInPage({ redirect }: { redirect: string | undefined }): ReactElement {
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
  // Said before anyone types: a member whose password changed since the backup
  // would otherwise hear only that it is wrong. A failed read says nothing.
  const underMaintenance = useGetMaintenance().data?.data.underMaintenance;
  const saysMaintenance = step === "password" && underMaintenance === true;
  // What the page before did, for the account whose address the field holds.
  // Gone from the form shown again, where another address may be typed.
  const notice =
    step !== "password" || shown === "again"
      ? undefined
      : registeredEmail
        ? "Your account is created."
        : resetEmail
          ? "Your password is changed."
          : undefined;
  const saysEnded = step === "password" && !notice && sessionEnded === true;
  const noticeIds = [
    ...(notice || saysEnded ? [noticeId] : []),
    ...(saysMaintenance ? [maintenanceId] : []),
  ];

  function restart(): void {
    setEnded(undefined);
    setShown("again");
    setStep("password");
  }

  function openApp(): Promise<void> {
    // Back to the page that sent the member here, else the start.
    return navigate({ href: redirect ?? "/", replace: true });
  }

  // The password alone was enough, so two-factor authentication is off: the
  // offer of it comes first, and goes on to that page by itself where amplop
  // does not offer it.
  function openOffer(): Promise<void> {
    return navigate({ to: "/two-factor-setup", search: { redirect }, replace: true });
  }

  // The attempt ended (expired, used, or the account deactivated): only
  // starting again can continue (DESIGN.md "Outcome screens").
  if (step === "ended" && ended)
    return (
      <SignedOutPage title="This sign-in has ended" step="ended">
        <p>{userMessage(ended)}</p>
        <Button onPress={restart}>Start sign-in again</Button>
      </SignedOutPage>
    );

  return (
    <SignedOutPage
      title={step === "code" ? "Verify your sign-in" : "Sign in to amplop"}
      // The code step's instruction is its field's description: the field
      // takes focus there (DESIGN.md "Focus").
      lead={step === "code" ? undefined : "Use your email address and password."}
      step={step}
      // The title takes focus, so it reads the notices too.
      describedBy={noticeIds.join(" ") || undefined}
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
      {notice && <p id={noticeId}>{notice} Sign in with your new password.</p>}
      {/* Always there, so a screen reader announces a notice whose read ends
          after the title took focus. */}
      <output className="contents">
        {saysMaintenance && (
          <span id={maintenanceId} className="contents">
            <NoticeBox tone="neutral">
              amplop is under maintenance. Only administrators can sign in for now.
            </NoticeBox>
          </span>
        )}
      </output>
      {step === "code" ? (
        <CodeForm
          address={address}
          onDone={openApp}
          onEnded={(err) => {
            setEnded(err);
            setStep("ended");
          }}
          onRestart={restart}
        />
      ) : (
        <SignInForm
          // Again, what was typed last wins over what the page before handed on.
          email={shown === "again" ? address : (registeredEmail ?? resetEmail)}
          shown={shown}
          onDone={openOffer}
          onCodeRequired={(typed) => {
            setAddress(typed);
            setStep("code");
          }}
          onPasswordExpired={(typed) =>
            navigate({ to: "/forgot-password", state: { passwordExpiredEmail: typed } })
          }
        />
      )}
    </SignedOutPage>
  );
}
