import type { ReactElement } from "react";
import { useGetCurrentSession } from "@/api/generated/amplop";
import { loadedFreshMs } from "@/api/cached-read";
import { SettingsPage } from "@/components/settings-page";
import { MaintenanceBadge, MaintenanceSection } from "./section";
import { maintenanceName } from "./text";

/**
 * What the page says under its title.
 */
const maintenanceLead =
  "Maintenance closes amplop to everyone but administrators, e.g. while you work on the server.";

/**
 * MaintenancePage is whether amplop is under maintenance, and where an
 * administrator starts and ends it.
 */
export function MaintenancePage(): ReactElement {
  // Another administrator can have changed it since the session was read.
  const session = useGetCurrentSession({ query: { staleTime: loadedFreshMs } }).data?.data;

  return (
    <SettingsPage
      title={maintenanceName}
      aside={<MaintenanceBadge on={session?.underMaintenance ?? false} />}
      lead={maintenanceLead}
    >
      <MaintenanceSection />
    </SettingsPage>
  );
}
