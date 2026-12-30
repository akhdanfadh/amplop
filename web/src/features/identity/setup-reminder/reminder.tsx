import type { ReactElement } from "react";
import { Link, useMatchRoute } from "@tanstack/react-router";
import { MailWarningIcon, ShieldAlertIcon, type LucideIcon } from "lucide-react";
import { useGetCurrentSession, useGetSystemEmail } from "@/api/generated/amplop";
import { Banner } from "@/components/banner";
import { textLinkClass } from "@/components/link-style";
import { loadedFreshMs } from "@/api/cached-read";
import { systemEmailState } from "@/features/identity/system-email/state";

/**
 * A setup step the signed-in member can still owe.
 */
type Step = "setUpSystemEmail" | "testSystemEmail" | "verifyEmail";

/**
 * Each step's banner: its icon, where the step is done, what is not done and
 * what that stops, then the words of the link there.
 */
const steps = {
  setUpSystemEmail: {
    icon: MailWarningIcon,
    to: "/settings/system-email",
    notice:
      "Finish setting up system email: until it works, members can't reset a password or verify their address.",
    link: "Set up system email",
  },
  // The link already says what to do, so the notice says what waits for it:
  // the server opens registration only with tested settings.
  testSystemEmail: {
    icon: MailWarningIcon,
    to: "/settings/system-email",
    notice: "Finish setting up system email: until a test message passes, registration can't open.",
    link: "Send a test message",
  },
  // A forgotten password is the reason to verify: the reset page answers
  // every address alike, so it cannot say why no email arrived.
  verifyEmail: {
    icon: ShieldAlertIcon,
    to: "/settings/security",
    notice: "Your email address isn't verified, so a forgotten password can't be reset by email.",
    link: "Verify it in Security",
  },
} as const satisfies Record<Step, { icon: LucideIcon; to: string; notice: string; link: string }>;

/**
 * SetupReminder shows a banner for each setup step the signed-in member
 * owes, stacked in a landmark named for them: an administrator's system
 * email, while nothing is saved or the saved settings passed no test, then
 * the member's own unverified address. It shows nothing once every step is
 * done. System email is left out until its first read answers, and when
 * that read fails; a failed later read keeps the last answer, as the System
 * email page does.
 *
 * DESIGN: each banner follows its own fact from the server and none waits
 * for another; what a step cannot do yet, e.g. a verification link while
 * nothing is saved, the server refuses and says why.
 */
export function SetupReminder(): ReactElement | null {
  // Reread when the window regains focus, unlike the frame's other session
  // readers: the address is often verified from the email in another tab.
  const sessionRead = useGetCurrentSession({
    query: { refetchOnMount: false, refetchOnReconnect: false },
  });
  const session = sessionRead.data?.data;
  const admin = session?.role === "admin";
  // The System email page's own read: its saves and tests mark it out of
  // date, so the reminder follows them.
  const systemEmail = useGetSystemEmail({ query: { enabled: admin, staleTime: loadedFreshMs } });

  if (!session) return null;

  const state =
    admin && systemEmail.data ? systemEmailState(systemEmail.data.data.settings) : undefined;
  const owed: Step[] = [];
  if (state === "none") owed.push("setUpSystemEmail");
  if (state === "untested") owed.push("testSystemEmail");
  if (!session.emailVerified) owed.push("verifyEmail");
  if (owed.length === 0) return null;

  return (
    // Before where the page's keyboard starts, and outside its main: a
    // landmark lets a screen reader find them.
    <section aria-label="Setup reminders" className="flex shrink-0 flex-col">
      {owed.map((step) => (
        <StepBanner key={step} step={step} />
      ))}
    </section>
  );
}

/**
 * StepBanner is the banner for step: what is not done and what that stops,
 * then a link to where it is done, except on that page.
 */
function StepBanner({ step }: { step: Step }): ReactElement {
  const { icon, to, notice, link } = steps[step];
  const here = useMatchRoute()({ to });

  return (
    <Banner tone="info" icon={icon}>
      {notice}
      {/* A link to the page it is on would do nothing. */}
      {!here && (
        <>
          {" "}
          <Link to={to} className={textLinkClass}>
            {link}
          </Link>
          .
        </>
      )}
    </Banner>
  );
}
