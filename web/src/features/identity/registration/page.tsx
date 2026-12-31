import type { ReactElement } from "react";
import {
  useGetRegistrationSettings,
  type GetRegistrationSettingsQueryResult,
} from "@/api/generated/amplop";
import type { CurrentSession } from "@/api/generated/model";
import { useReadFailure } from "@/api/read-failure";
import { RefreshError } from "@/components/refresh-error";
import { loadedFreshMs } from "@/api/cached-read";
import { RegistrationBadge, RegistrationSection } from "./section";
import { registrationName } from "./text";
import { SettingsPage } from "@/components/settings-page";

/**
 * RegistrationPage is whether visitors can create their own accounts.
 * session is the signed-in member's, and loaded the settings its route read
 * before the page drew.
 */
export function RegistrationPage({
  session,
  loaded,
}: {
  session: CurrentSession;
  loaded: GetRegistrationSettingsQueryResult;
}): ReactElement {
  const read = useGetRegistrationSettings({ query: { staleTime: loadedFreshMs } });
  const failure = useReadFailure(read);
  const settings = (read.data ?? loaded).data;

  return (
    <SettingsPage
      title={registrationName}
      aside={<RegistrationBadge status={settings.status} />}
      lead="Whether visitors can create their own member account on this amplop."
    >
      <RefreshError message="Couldn't refresh registration." failure={failure} />
      <RegistrationSection settings={settings} email={session.email} />
    </SettingsPage>
  );
}
