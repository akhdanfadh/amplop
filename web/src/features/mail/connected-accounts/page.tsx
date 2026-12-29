import { useEffect, useState, type ReactElement } from "react";
import { useNavigate } from "@tanstack/react-router";
import { isSessionEnded } from "@/api/session";
import {
  useListAccountProviders,
  useListConnectedAccounts,
  type ListAccountProvidersQueryResult,
  type ListConnectedAccountsQueryResult,
} from "@/api/generated/amplop";
import { loadedFreshMs } from "@/api/cached-read";
import type { ConnectOutcome, CurrentSession } from "@/api/generated/model";
import { joinFailures, useReadFailure } from "@/api/read-failure";
import { RefreshError } from "@/components/refresh-error";
import { AccountList } from "./list";
import { refreshInterval, syncNowRefresh } from "./sync";
import {
  listReadFailed,
  outcomeNotice,
  pageLead,
  connectedAccountsName,
  type PageNotice,
} from "./text";
import { SettingsPage } from "@/components/settings-page";

/**
 * ConnectedAccountsPage lists the member's Gmail accounts, connects one
 * through Google, and renames, checks, reconnects, and disconnects each.
 * Google's return lands here with how it ended, outcome, which the notice
 * says. session is the signed-in member's, and loadedList and
 * loadedProviders the accounts and the providers its route read before the
 * page drew.
 */
export function ConnectedAccountsPage({
  session,
  outcome,
  loadedList,
  loadedProviders,
}: {
  session: CurrentSession;
  outcome: ConnectOutcome | undefined;
  loadedList: ListConnectedAccountsQueryResult;
  loadedProviders: ListAccountProvidersQueryResult;
}): ReactElement {
  const navigate = useNavigate();
  // What happened last, under the lead, until the next action.
  const [notice, setNotice] = useState<PageNotice>();
  // When the fast reads after the last Check now end, in milliseconds since
  // the epoch.
  const [fastUntil, setFastUntil] = useState(0);
  const list = useListConnectedAccounts({
    query: {
      staleTime: loadedFreshMs,
      refetchInterval: (query) => refreshInterval(query.state.data?.data, Date.now(), fastUntil),
    },
  });
  const providers = useListAccountProviders({ query: { staleTime: loadedFreshMs } });
  const accounts = (list.data ?? loadedList).data.accounts;
  const listFailure = useReadFailure(list);
  const providersFailure = useReadFailure(providers);
  // Of two failed refreshes, the one that is not amplop's own 401, which the
  // session-end rule answers (watchSessionEnd).
  const refreshFailed = [listFailure.error, providersFailure.error].find(
    (err) => err && !isSessionEnded(err),
  );
  const offered = (providers.data ?? loadedProviders).data.offered.includes("gmail");

  useEffect(() => {
    if (!outcome) return;
    // 1. Remove the outcome from the address: reloading, or coming back with
    // Back, would otherwise report an old connection as if it had just ended.
    // 2. Then show it.
    void navigate({ to: "/settings/connected-accounts", search: {}, replace: true }).then(() =>
      setNotice(outcomeNotice(outcome)),
    );
  }, [outcome, navigate]);

  return (
    <SettingsPage
      title={connectedAccountsName}
      lead={pageLead}
      notice={notice?.text}
      noticeTone={notice?.tone}
    >
      <RefreshError
        message={listReadFailed}
        failure={{ ...joinFailures(listFailure, providersFailure), error: refreshFailed ?? null }}
      />
      <AccountList
        accounts={accounts}
        offered={offered}
        admin={session.role === "admin"}
        onNotice={setNotice}
        onSyncStarted={() => setFastUntil(Date.now() + syncNowRefresh)}
      />
    </SettingsPage>
  );
}
