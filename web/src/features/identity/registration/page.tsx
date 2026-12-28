import type { ReactElement } from "react";
import { isSessionEnded } from "@/api/session";
import {
  useGetRegistrationSettings,
  type GetRegistrationSettingsQueryResult,
} from "@/api/generated/amplop";
import { userMessage } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import { ReadError } from "@/components/read-error";
import { loadedFreshMs } from "@/api/cached-read";
import { RegistrationBadge, RegistrationSection } from "./section";
import { readFailed, registrationLead, registrationName } from "./text";
import { SettingsPage } from "@/components/settings-page";

/**
 * RegistrationPage is whether visitors can create their own accounts.
 * loaded is the settings its route read before the page drew.
 */
export function RegistrationPage({
  loaded,
}: {
  loaded: GetRegistrationSettingsQueryResult;
}): ReactElement {
  const read = useGetRegistrationSettings({ query: { staleTime: loadedFreshMs } });
  const failure = useReadFailure(read);
  const settings = (read.data ?? loaded).data;

  return (
    <SettingsPage
      title={registrationName}
      aside={<RegistrationBadge status={settings.status} />}
      lead={registrationLead}
    >
      {/* A failed refresh keeps the section and says why (DESIGN.md
          "States"); amplop's own 401 is the session-end rule's. */}
      {failure.error && !isSessionEnded(failure.error) && (
        <div className="py-6 text-sm">
          <ReadError message={`${readFailed} ${userMessage(failure.error)}`} failure={failure} />
        </div>
      )}
      <RegistrationSection settings={settings} />
    </SettingsPage>
  );
}
