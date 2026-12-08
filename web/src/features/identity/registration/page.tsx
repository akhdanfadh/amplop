import type { ReactElement } from "react";
import {
  useGetRegistrationSettings,
  type GetRegistrationSettingsQueryResult,
} from "@/api/generated/amplop";
import { userMessage } from "@/api/problem";
import { ReadError } from "@/components/read-error";
import { loadedFreshMs } from "@/api/cached-read";
import { RegistrationBadge, RegistrationSection } from "./section";
import { readFailed, registrationLead, registrationName } from "./text";
import { SettingsPage } from "@/components/settings-page";

const unauthorized = 401;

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
  const settings = (read.data ?? loaded).data;

  return (
    <SettingsPage
      title={registrationName}
      aside={<RegistrationBadge status={settings.status} />}
      lead={registrationLead}
    >
      {/* A failed refresh keeps the section and says why (DESIGN.md
          "States"); a 401 is the session-end rule's. */}
      {read.error && read.error.status !== unauthorized && (
        <div className="py-6 text-sm">
          <ReadError
            message={`${readFailed} ${userMessage(read.error)}`}
            error={read.error}
            retrying={read.isFetching}
            onRetry={() => void read.refetch()}
          />
        </div>
      )}
      <RegistrationSection settings={settings} />
    </SettingsPage>
  );
}
