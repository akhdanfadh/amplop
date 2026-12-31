import type { ReactElement, ReactNode } from "react";
import { CircleAlertIcon, CircleCheckIcon } from "lucide-react";
import type { SystemEmailSettings } from "@/api/generated/model";
import { Address } from "@/components/address";
import { StatusBadge } from "@/components/status-badge";
import { When } from "@/components/when";
import { systemEmailState, type SystemEmailState } from "./state";
import { securityNames } from "./text";

/**
 * The badge beside the title: whether amplop can send its own email.
 */
const badgeText = {
  tested: "Tested",
  // True after a failed test as before any: Go clears the tested time
  // when a test fails, or when no key opens the saved password.
  untested: "Not confirmed",
  none: "Not set up",
} satisfies Record<SystemEmailState, string>;

/**
 * Summary lists the saved settings, the password only as saved or not, then
 * when they were last saved and from whose account.
 */
export function Summary({ settings }: { settings: SystemEmailSettings }): ReactElement {
  const rows: [string, ReactNode][] = [
    ["Server", settings.host],
    ["Port", String(settings.port)],
    [
      "Security",
      settings.security === "none" ? "None, not encrypted" : securityNames[settings.security],
    ],
    ["Username", settings.username || "None, no sign-in"],
    ["Password", settings.hasPassword ? "Saved" : "None"],
    // How a mail app shows a sender (RFC 5322 section 3.4's name-addr); the
    // name is isolated, so a right-to-left one keeps the brackets in place.
    [
      "From",
      <>
        <bdi>{settings.fromName}</bdi> &lt;{settings.fromAddress}&gt;
      </>,
    ],
    [
      "Last saved",
      <>
        <When iso={settings.savedAt} show="day-and-time" />, from{" "}
        <Address email={settings.savedByEmail} after="'s" /> member account
      </>,
    ],
  ];
  return (
    // A narrow page puts each name over its value, so a long host keeps a
    // readable width.
    <dl className="grid w-full grid-cols-1 gap-x-6 text-sm @xs:grid-cols-[minmax(0,auto)_minmax(0,1fr)] @xs:gap-y-2">
      {rows.map(([term, value]) => (
        <div key={term} className="contents">
          <dt className="text-muted-foreground">{term}</dt>
          {/* A host, an address, or a long name breaks where it must. */}
          <dd className="mb-2 wrap-anywhere @xs:mb-0">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

/**
 * SystemEmailBadge says whether amplop can send its own email
 * (systemEmailState) with settings, undefined when none are saved.
 */
export function SystemEmailBadge({
  settings,
}: {
  settings: SystemEmailSettings | undefined;
}): ReactElement {
  const state = systemEmailState(settings);
  if (state === "tested")
    return (
      <StatusBadge tone="success" icon={CircleCheckIcon}>
        {badgeText.tested}
      </StatusBadge>
    );
  return (
    <StatusBadge tone="warning" icon={CircleAlertIcon}>
      {badgeText[state]}
    </StatusBadge>
  );
}
