import { useEffect, useState, type ReactElement } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { ChevronLeftIcon } from "lucide-react";
import { useGetCurrentSession, useGetTOTPStatus } from "@/api/generated/amplop";
import type { CurrentSession, TotpStatus } from "@/api/generated/model";
import { cn } from "@/lib/cn";
import { lineLinkClass } from "@/components/link-style";
import { stepEnterClass } from "@/components/step-change";
import { SettingsPage } from "@/components/settings-page";
import { securityName } from "@/features/identity/security/text";
import { BackupCodesSection, TurnOffSection, type OpenSection } from "./manage";
import { TwoFactorBadge } from "./security-section";
import { useSetupFlow, type SetupStage } from "./setup";
import { backupText, setUpName, setupLead, twoFactorAbout, twoFactorTitle } from "./text";

/**
 * TwoFactorPage is two-factor authentication's own page, under Security:
 * the setup while it is off, or, while it is on, replacing the backup codes
 * and turning it off. session is the signed-in member's. A task of several
 * steps gets a page of its own rather than growing inside Security.
 */
export function TwoFactorPage({ session }: { session: CurrentSession }): ReactElement {
  const navigate = useNavigate();
  const status = useGetTOTPStatus({ query: { networkMode: "always" } });
  // The live role: a refused turn-off rereads it, e.g. for a member made an
  // administrator since the page opened.
  const reader = useGetCurrentSession({ query: { networkMode: "always" } });
  const role = reader.data?.data.role ?? session.role;
  const current = status.data?.data;
  const on = current?.status === "on";
  // Whether this page has shown two-factor authentication on.
  const [shownOn, setShownOn] = useState(false);
  // Set while rendering, as React's "Adjusting some state when a prop
  // changes" does, so no render shows the setup in between.
  if (on && !shownOn) setShownOn(true);
  // A read that finds it off after that, e.g. a turn-off's own answer, one
  // whose answer was lost, or one from another tab, means it was turned off.
  const turnedOff = shownOn && current !== undefined && !on;
  const back = (
    // Named for where it goes back to: the sidebar has a Security link too.
    <Link
      to="/settings/security"
      aria-label={`Back to ${securityName}`}
      className={cn(lineLinkClass, "-mt-3 mb-1 gap-1 text-sm")}
    >
      <ChevronLeftIcon aria-hidden="true" className="size-4" />
      {securityName}
    </Link>
  );

  function backToSecurity(change: "on" | "off" | "canceled"): void {
    void navigate({
      to: "/settings/security",
      state: { twoFactorChange: change },
      ignoreBlocker: true,
    });
  }

  useEffect(() => {
    if (!turnedOff) return;
    void navigate({
      to: "/settings/security",
      state: { twoFactorChange: "off" },
      ignoreBlocker: true,
    });
  }, [turnedOff, navigate]);

  // Security takes over at once; the setup must not flash in between.
  if (turnedOff) return <></>;
  if (on)
    return (
      <Manage status={current} role={role} back={back} onStale={() => void status.refetch()} />
    );

  return (
    <Setup
      email={session.email}
      back={back}
      onFinished={() => backToSecurity("on")}
      onCanceled={() => backToSecurity("canceled")}
    />
  );
}

/**
 * Setup is the page while two-factor authentication is off: the setup's
 * current step, which fades in as it changes (stepEnterClass); the
 * first step is there at once.
 */
function Setup({
  email,
  back,
  onFinished,
  onCanceled,
}: {
  email: string;
  back: ReactElement;
  onFinished: () => void;
  onCanceled: () => void;
}): ReactElement {
  const { stage, content } = useSetupFlow({ email, onFinished, onCanceled });
  // Until the status is read, the page may yet be the one for managing it.
  const reading = stage === "loading" || stage === "error";
  // The first step shown after the read, and whether a later one has come.
  // Set while rendering, React's way to keep what an earlier render saw.
  const [first, setFirst] = useState<SetupStage>();
  const [stepped, setStepped] = useState(false);
  if (!reading && first === undefined) setFirst(stage);
  if (!reading && first !== undefined && !stepped && stage !== first) setStepped(true);
  return (
    <SettingsPage
      title={reading ? twoFactorTitle : setUpName}
      lead={reading ? twoFactorAbout : setupLead}
      back={back}
    >
      {/* Keyed by step, so each step enters afresh. */}
      <div key={stage} className={cn("py-6", stepped && stepEnterClass)}>
        {content}
      </div>
    </SettingsPage>
  );
}

/**
 * Manage is the page while two-factor authentication is on, with one
 * section open at a time. status is the one to show. Its notice reports
 * replaced backup codes.
 */
function Manage({
  status,
  role,
  back,
  onStale,
}: {
  status: TotpStatus;
  role: "member" | "admin";
  back: ReactElement;
  onStale: () => void;
}): ReactElement {
  const [notice, setNotice] = useState("");
  const [open, setOpen] = useState<OpenSection>("none");
  // Turning off is a member's; a role changed to administrator closes its
  // form, so the other section opens again.
  if (role !== "member" && open === "turnOff") setOpen("none");

  function openSection(next: OpenSection): void {
    setOpen(next);
    if (next !== "none") setNotice("");
  }

  return (
    <SettingsPage
      title={twoFactorTitle}
      aside={<TwoFactorBadge />}
      lead={twoFactorAbout}
      back={back}
      notice={notice}
    >
      <BackupCodesSection
        status={status}
        open={open}
        onOpen={openSection}
        onStale={onStale}
        onReplaced={() => setNotice(backupText.replaced)}
      />
      <TurnOffSection role={role} open={open} onOpen={openSection} onStale={onStale} />
    </SettingsPage>
  );
}
