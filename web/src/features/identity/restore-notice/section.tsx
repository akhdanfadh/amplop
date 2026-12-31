import type { ReactElement } from "react";
import { Link } from "@tanstack/react-router";
import type { RestoreNotice } from "@/api/generated/model";
import { textLinkClass } from "@/components/link-style";
import { SettingsSection } from "@/components/settings-page";
import { DataFrom } from "./data-from";

/**
 * RestoreNoticeSection is Security's way back to the page about the last
 * restore, once the member dismissed the banner that leads there.
 */
export function RestoreNoticeSection({ notice }: { notice: RestoreNotice }): ReactElement {
  return (
    <SettingsSection
      title="Restored from a backup"
      about="What might have changed, and what to check."
    >
      <p>
        amplop went back to how it was <DataFrom notice={notice} />.{" "}
        <Link to="/settings/restore-notice" className={textLinkClass}>
          See what to check
        </Link>
      </p>
    </SettingsSection>
  );
}
