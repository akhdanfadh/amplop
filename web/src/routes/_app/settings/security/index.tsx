import { createFileRoute } from "@tanstack/react-router";
import { SecurityPage } from "@/features/identity/security/page";

export const Route = createFileRoute("/_app/settings/security/")({
  component: SecurityPage,
  head: () => ({ meta: [{ title: "Security - amplop" }] }),
});
