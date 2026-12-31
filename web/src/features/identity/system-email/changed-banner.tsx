import type { ReactElement } from "react";
import { Link, useMatchRoute } from "@tanstack/react-router";
import { MailWarningIcon } from "lucide-react";
import { useGetSystemEmail } from "@/api/generated/amplop";
import { loadedFreshMs } from "@/api/cached-read";
import { useSignedInSession } from "@/api/session";
import { Address } from "@/components/address";
import { ConditionBanner } from "@/components/banner";
import { textLinkClass } from "@/components/link-style";
import { When } from "@/components/when";
import { changedBy } from "./text";

/**
 * The words of the link to the settings, plain text on their page.
 */
const checkSettings = "check the settings";

/**
 * SystemEmailChanged tells an administrator, on every signed-in page, that a
 * save replaced the system email settings: when, from whose account, and
 * until when it says so. It shows while the settings' last answer holds that
 * time, and nothing otherwise.
 *
 * DESIGN: the server alone says when it ends, so a page left open past that
 * keeps it until its next read, and another administrator's open page learns
 * of a save at its next read. When the first read of the settings fails,
 * there is none until one works. Why nothing dismisses it is in DESIGN.md,
 * "Feedback", "Banners".
 */
export function SystemEmailChanged(): ReactElement {
  const session = useSignedInSession();
  const admin = session?.role === "admin";
  // The setup reminder's read, so this adds none.
  const systemEmail = useGetSystemEmail({ query: { enabled: admin, staleTime: loadedFreshMs } });
  // The cache may still hold an answer that is not this member's to see.
  const settings = admin ? systemEmail.data?.data.settings : undefined;

  return (
    <ConditionBanner tone="info" label="System email changed" icon={MailWarningIcon}>
      {session && settings?.changeShownUntil && (
        <Change
          savedAt={settings.savedAt}
          savedByEmail={settings.savedByEmail}
          reader={session.email}
          shownUntil={settings.changeShownUntil}
        />
      )}
    </ConditionBanner>
  );
}

/**
 * Change is the banner's words for the member whose address is reader: a save
 * at savedAt from the account with savedByEmail, shown until shownUntil.
 */
function Change({
  savedAt,
  savedByEmail,
  reader,
  shownUntil,
}: {
  savedAt: string;
  savedByEmail: string;
  reader: string;
  shownUntil: string;
}): ReactElement {
  // A link to the page it is on would do nothing.
  const here = useMatchRoute()({ to: "/settings/system-email" });
  const { address, advice } = changedBy(savedByEmail, reader);

  return (
    <>
      System email was changed on <When iso={savedAt} show="day-and-time" /> from{" "}
      {address === undefined ? (
        "your account"
      ) : (
        <>
          <Address email={address} after="'s" /> member account
        </>
      )}
      . {advice}{" "}
      {here ? (
        checkSettings
      ) : (
        <Link to="/settings/system-email" className={textLinkClass}>
          {checkSettings}
        </Link>
      )}
      . Shown until <When iso={shownUntil} show="day" />.
    </>
  );
}
