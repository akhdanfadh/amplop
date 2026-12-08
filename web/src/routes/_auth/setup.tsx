import { createFileRoute } from "@tanstack/react-router";
import { SetupPage } from "@/features/identity/setup/page";

export const Route = createFileRoute("/_auth/setup")({
  component: SetupPage,
  head: () => ({ meta: [{ title: "Set up amplop" }] }),
});
