import { useEffect, useState, type ReactElement } from "react";
import { Link, useNavigate, type HistoryState } from "@tanstack/react-router";
import { ChevronLeftIcon } from "lucide-react";
import { loadedFreshMs } from "@/api/cached-read";
import { useGetCurrentSession, useGetTOTPStatus } from "@/api/generated/amplop";
import type { CurrentSession, TotpStatus } from "@/api/generated/model";
import { cn } from "@/lib/cn";
import { lineLinkClass } from "@/components/link-style";
import { stepEnterClass } from "@/components/step-change";
import { SettingsPage } from "@/components/settings-page";
import { securityName } from "@/features/identity/security/text";
import { BackupCodesSection, TurnOffSection, type OpenSection } from "./manage";
import { TwoFactorBadge } from "./security-section";
import { useSetupFlow } from "./setup";
import { setUpName, twoFactorAbout, twoFactorTitle } from "./text";

/**
 * TwoFactorPage is two-factor authentication's own page, under Security:
 * the setup while it is off, or, while it is on, replacing the backup codes
 * and turning it off. session is the signed-in member's. A task of several
 * steps gets a page of its own rather than growing inside Security.
 */
export function TwoFactorPage({ session }: { session: CurrentSession }): ReactElement {
  const navigate = useNavigate();
  // Read by the loader first. Not passed on as a prop: a finish drops the
  // status on purpose (resetSession), and after a Back on the way to Security a
  // copy would show the password step again. "always": a return to the tab reads
  // it also while it counts as fresh, e.g. right after a cancel in another tab.
  const status = useGetTOTPStatus({
    query: { staleTime: loadedFreshMs, refetchOnWindowFocus: "always", networkMode: "always" },
  });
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
  // What ended this page's task: a setup finished or canceled here, or two-factor
  // turned off, here or elsewhere. The page then leaves, and Security says it.
  const [change, setChange] = useState<HistoryState["twoFactorChange"]>();
  // A read that finds it off after this page showed it on, e.g. a turn-off's
  // own answer, one whose answer was lost, or one from another tab, means it
  // was turned off.
  if (shownOn && current !== undefined && !on && !change) setChange("off");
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

  useEffect(() => {
    if (!change) return;
    void navigate({
      to: "/settings/security",
      state: { twoFactorChange: change },
      ignoreBlocker: true,
    }).then(() => {
      // Still here only where Back won over it: the page then starts afresh.
      setShownOn(false);
      setChange(undefined);
    });
  }, [change, navigate]);

  // Security takes over at once. Until it draws, this page would follow the
  // status its last answer changed, and show e.g. the setup's first step.
  if (change) return <></>;
  if (on)
    return (
      <Manage status={current} role={role} back={back} onStale={() => void status.refetch()} />
    );

  return (
    <Setup
      email={session.email}
      back={back}
      onFinished={() => setChange("on")}
      onCanceled={() => setChange("canceled")}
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
  const { stage, step, later, content } = useSetupFlow({ email, onFinished, onCanceled });
  // Until the status is read, the page may yet be the one for managing it.
  const reading = stage === "loading" || stage === "error";
  return (
    <SettingsPage
      title={reading ? twoFactorTitle : setUpName}
      lead={
        reading
          ? twoFactorAbout
          : "Add amplop to an authenticator app, then save your backup codes."
      }
      back={back}
    >
      {/* Keyed by step, so each step enters afresh. */}
      <div key={step} className={cn("py-6", later && stepEnterClass)}>
        {content}
      </div>
    </SettingsPage>
  );
}

/**
 * Manage is the page while two-factor authentication is on, with one
 * section open at a time. status is the one to show.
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
  const [open, setOpen] = useState<OpenSection>("none");
  // Turning off is a member's; a role changed to administrator closes its
  // form, so the other section opens again.
  if (role !== "member" && open === "turnOff") setOpen("none");

  return (
    <SettingsPage
      title={twoFactorTitle}
      aside={<TwoFactorBadge on />}
      lead={twoFactorAbout}
      back={back}
    >
      <BackupCodesSection status={status} open={open} onOpen={setOpen} onStale={onStale} />
      <TurnOffSection role={role} open={open} onOpen={setOpen} />
    </SettingsPage>
  );
}
