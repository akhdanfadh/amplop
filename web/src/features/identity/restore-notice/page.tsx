import type { ReactElement, ReactNode } from "react";
import { Link, type LinkProps } from "@tanstack/react-router";
import { textLinkClass } from "@/components/link-style";
import { SettingsList, SettingsRow } from "@/components/settings-list";
import { SettingsPage, SettingsSection } from "@/components/settings-page";
import { EndSection } from "@/features/identity/maintenance/end-section";
import { PasswordsSection } from "@/features/identity/maintenance/passwords-section";
import { cn } from "@/lib/cn";

/**
 * RestoreNoticePage says what an administrator checks after a restore from a
 * backup, chooses what becomes of passwords, and ends maintenance.
 */
export function RestoreNoticePage(): ReactElement {
  return (
    <SettingsPage
      title="Restored from a backup"
      lead="amplop went back to how it was when the backup was made."
    >
      <SettingsSection
        title="This amplop"
        about="The restore might have undone changes administrators made."
      >
        <SettingsList>
          <Check name="Members" to="/settings/members">
            Someone who was deactivated might be active again, someone who was reactivated might be
            deactivated again, and someone who joined might have to register again.
          </Check>
          <Check name="Registration" to="/settings/registration">
            It might be open again, or closed again. Check that it&apos;s as you want it.
          </Check>
          <Check name="System email" to="/settings/system-email">
            Its settings might be older ones: check that they are for the mail server you use now,
            then send a test message to see whether they work.
          </Check>
        </SettingsList>
      </SettingsSection>
      <PasswordsSection />
      <EndSection />
    </SettingsPage>
  );
}

/**
 * Check is one thing to look at: its name, which is also its page's, what the
 * restore can have done to it, and a link to that page.
 */
function Check({
  name,
  to,
  children,
}: {
  name: string;
  to: LinkProps["to"];
  children: ReactNode;
}): ReactElement {
  return (
    <SettingsRow>
      <p className="font-medium">{name}</p>
      <p className="text-muted-foreground">
        {children}{" "}
        {/* A block of its own, so its two or three words move to the next line
            together. */}
        <Link to={to} className={cn(textLinkClass, "inline-block")}>
          Open {name}
        </Link>
      </p>
    </SettingsRow>
  );
}
