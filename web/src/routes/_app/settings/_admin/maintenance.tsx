import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { MaintenancePage } from "@/features/identity/maintenance/page";

/**
 * Where an administrator starts and ends maintenance.
 */
export const Route = createFileRoute("/_app/settings/_admin/maintenance")({
  component: Maintenance,
  head: () => ({ meta: [{ title: "Maintenance - amplop" }] }),
});

function Maintenance(): ReactElement {
  return <MaintenancePage />;
}
