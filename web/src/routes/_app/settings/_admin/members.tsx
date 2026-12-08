import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { getListMembersQueryOptions } from "@/api/generated/amplop";
import { cachedLoader } from "@/api/cached-read";
import { MembersPage } from "@/features/identity/members/page";

/**
 * membersLoader reads what the page shows before it draws.
 */
const membersLoader = cachedLoader(getListMembersQueryOptions);

export const Route = createFileRoute("/_app/settings/_admin/members")({
  loader: membersLoader,
  component: Members,
  head: () => ({ meta: [{ title: "Members - amplop" }] }),
});

function Members(): ReactElement {
  const { session } = Route.useRouteContext();
  return <MembersPage session={session} loaded={Route.useLoaderData()} />;
}
