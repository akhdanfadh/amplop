import type { ReactElement, ReactNode } from "react";
import { Link, type LinkProps } from "@tanstack/react-router";
import type { CurrentSession } from "@/api/generated/model";
import { useLiveSession } from "@/api/session";
import { textLinkClass } from "@/components/link-style";
import { SettingsList, SettingsRow } from "@/components/settings-list";
import { SettingsPage, SettingsSection } from "@/components/settings-page";
import { When } from "@/components/when";
import { EndSection } from "@/features/identity/maintenance/end-section";
import { PasswordsSection } from "@/features/identity/maintenance/passwords-section";
import { cn } from "@/lib/cn";
import { DataFrom } from "./data-from";
import { DismissSection } from "./dismiss-section";
import { RestoreEmailsSection } from "./emails-section";

/**
 * RestoreNoticePage says what a restore from a backup can have undone. An
 * administrator reads first what to check in this amplop, chooses what becomes
 * of passwords, and ends the maintenance the restore started, then sees whom
 * amplop could not email. Whoever has a notice then reads what to check in their
 * own account, and dismisses it.
 *
 * DESIGN: it asks the member to look, and never says that only what they
 * changed after that time is gone: the time can be before the backup, or later
 * (dataAsOf in the API contract). It also stands alone, since a member may have
 * got no email. This amplop comes first, since everyone waits for the end of
 * maintenance, and a new password can be set only after it.
 */
export function RestoreNoticePage(): ReactElement {
  // As it is now: maintenance can end, or amplop be restored again, while the
  // page is open.
  const session = useLiveSession();
  const isAdmin = session?.role === "admin";
  // Setup made an administrator without one after the restore, so the backup
  // held no account: nothing of theirs went back, and nobody is emailed.
  const notice = session?.restoreNotice;
  // The maintenance the restore started. One started by hand since changes only
  // what the password line says.
  const isRestoreMaintenance = session?.maintenanceReason === "restore";

  return (
    <SettingsPage title="Restored from a backup" lead={<Lead notice={notice} />}>
      {isAdmin && (
        <>
          <SettingsSection
            title="This amplop"
            about="The restore might have undone changes administrators made."
          >
            <SettingsList>
              <Check name="Members" to="/settings/members">
                Someone who was deactivated might be active again, and someone who was reactivated
                might be deactivated again. Someone who joined might have to register again: amplop
                can&apos;t email them, so tell them yourself.
              </Check>
              <Check name="Registration" to="/settings/registration">
                It might be open again, or closed again. Check that it&apos;s as you want it.
              </Check>
              <Check name="System email" to="/settings/system-email">
                Its settings might be older ones: check that they are for the mail server you use
                now, then send a test message to see whether they work.
              </Check>
            </SettingsList>
          </SettingsSection>
          <PasswordsSection />
          <EndSection>
            {notice && <p>Before you leave, check your own account, further down.</p>}
          </EndSection>
          {/* Before that end only administrators are emailed, and it emails everyone
              left. */}
          {notice && !isRestoreMaintenance && <RestoreEmailsSection />}
        </>
      )}
      {notice && (
        <SettingsSection
          title="Your account"
          about="If all of this is as you expect, there's nothing to do."
        >
          <SettingsList>
            {/* A member has just chosen a new one, unless the administrator kept
                the old ones on purpose. */}
            {isAdmin && <PasswordCheck session={session} />}
            <Check name="Two-factor authentication" to="/settings/security" page="Security">
              If you had it on, check that it still is. If you&apos;ve set it up again since the
              backup was made, amplop went back to the earlier setup:{" "}
              {isAdmin
                ? "reset your password, then turn it off and set it up again."
                : "turn it off, then set it up again."}{" "}
              If you&apos;ve saved new backup codes since the backup was made, they might not work:
              make new ones.
            </Check>
            <Check name="Connected accounts" to="/settings/connected-accounts">
              Check that the accounts you use are there, and that none you disconnected is back.
            </Check>
            <Check name="Messages" to="/mail/outbox" page="Outbox">
              A message that was waiting to be sent when the backup was made might not have gone
              out. If it&apos;s in your Outbox, check Sent in Gmail before you send it again.
            </Check>
          </SettingsList>
        </SettingsSection>
      )}
      {notice && !isRestoreMaintenance && <DismissSection notice={notice} isAdmin={isAdmin} />}
    </SettingsPage>
  );
}

/**
 * Lead says how far back amplop went: to the time the data is from, or, where
 * amplop does not know it, to the backup, with the day of the restore. Without
 * a notice it knows neither.
 */
function Lead({ notice }: { notice: CurrentSession["restoreNotice"] }): ReactElement {
  if (!notice) return <>amplop went back to how it was when the backup was made.</>;
  return (
    <>
      amplop{" "}
      {!notice.dataAsOf && (
        <>
          was restored on <When iso={notice.restoredAt} show="day" /> and{" "}
        </>
      )}
      went back to how it was <DataFrom notice={notice} />. Your mail in Gmail isn&apos;t affected.
    </>
  );
}

/**
 * PasswordCheck is the check of an administrator's own password: a link to
 * reset it, or, while a reset can't work, what session's account waits for: the
 * end of maintenance, a verified address, or both.
 *
 * A reset also needs working system email, which this does not say; #192 tracks
 * changing the password without one.
 */
function PasswordCheck({ session }: { session: CurrentSession }): ReactElement {
  const { underMaintenance, emailVerified } = session;
  return (
    <Check
      name="Your password"
      // Where the address is verified.
      to={emailVerified ? undefined : "/settings/security"}
      page="Security"
    >
      Did an older password let you in?{" "}
      {!underMaintenance && emailVerified ? (
        <>
          If so,{" "}
          <Link to="/forgot-password" className={textLinkClass}>
            reset your password
          </Link>
          .
        </>
      ) : (
        <>
          You can reset it once {underMaintenance && "maintenance has ended"}
          {underMaintenance && !emailVerified && " and "}
          {!emailVerified && "your email address is verified"}.
        </>
      )}
    </Check>
  );
}

/**
 * Check is one thing to look at: its name, what the restore can have done to
 * it, and, where a page shows it, a link there. page is that page's name, the
 * check's own when left out.
 */
function Check({
  name,
  to,
  page = name,
  children,
}: {
  name: string;
  to?: LinkProps["to"];
  page?: string;
  children: ReactNode;
}): ReactElement {
  return (
    <SettingsRow>
      <p className="font-medium">{name}</p>
      <p className="text-muted-foreground">
        {children}
        {to && (
          <>
            {" "}
            {/* A block of its own, so its few words move to the next line
                together. */}
            <Link to={to} className={cn(textLinkClass, "inline-block")}>
              Open {page}
            </Link>
          </>
        )}
      </p>
    </SettingsRow>
  );
}
