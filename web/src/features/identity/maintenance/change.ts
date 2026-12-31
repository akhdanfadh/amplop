import type { QueryClient } from "@tanstack/react-query";
import {
  getGetCurrentSessionQueryKey,
  getGetMaintenanceQueryKey,
  getGetMaintenanceSettingsQueryKey,
  getGetRegistrationQueryKey,
  getListRestoreEmailsQueryKey,
} from "@/api/generated/amplop";
import type { NewMaintenanceState, ResponseCurrentSession } from "@/api/generated/model";

/**
 * maintenanceWrite returns the callbacks of the write that starts maintenance
 * by hand or ends it: the session read shows the new state at once, and the
 * reads it changes are read again.
 */
export function maintenanceWrite(client: QueryClient) {
  return {
    onSuccess: (_: unknown, { data: { underMaintenance } }: { data: NewMaintenanceState }) =>
      client.setQueryData<ResponseCurrentSession>(
        getGetCurrentSessionQueryKey(),
        (session) =>
          session && {
            ...session,
            data: {
              ...session.data,
              underMaintenance,
              maintenanceReason: underMaintenance ? "by-hand" : null,
            },
          },
      ),
    // Every outcome, a lost answer included, is settled by the server's reads.
    // This also drops a session read that started before the write, which would
    // show the old state.
    onSettled: () => {
      void client.invalidateQueries({ queryKey: getGetCurrentSessionQueryKey() });
      void client.invalidateQueries({ queryKey: getGetMaintenanceQueryKey() });
      void client.invalidateQueries({ queryKey: getGetMaintenanceSettingsQueryKey() });
      void client.invalidateQueries({ queryKey: getGetRegistrationQueryKey() });
      // The end of a restore's maintenance emails those left.
      void client.invalidateQueries({ queryKey: getListRestoreEmailsQueryKey() });
    },
  };
}
