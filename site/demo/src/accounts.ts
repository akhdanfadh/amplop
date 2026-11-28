import { http } from "msw";
import type {
  ListedAccount,
  ResponseAccountProviders,
  ResponseAccountSync,
  ResponseConnectedAccounts,
} from "@/api/generated/model";
import { accountNotFound, api, json, readOnly } from "./respond";
import { accountOf, accounts, type Account } from "./store";

// The Connected Accounts operations: the two made-up Gmail accounts, each
// always in sync. A check for new mail answers as Gmail had nothing new;
// changing an account or connecting one is refused.

const connectRefused = () => readOnly("The demo can't connect a Gmail account.");

// sync returns an account's sync as just finished.
function sync(): ListedAccount["sync"] {
  return {
    failedAt: null,
    failure: null,
    lastSyncedAt: new Date(Date.now() - 20_000).toISOString(),
    messagesSoFar: null,
    status: "complete",
  };
}

// listed returns an account as List Connected Accounts shows it: usable,
// in sync, and allowed everything the member may ask of it.
function listed(account: Account): ListedAccount {
  return {
    allowedActions: ["sync", "send", "change-mail", "rename", "disconnect"],
    color: account.color,
    createdAt: account.createdAt,
    email: account.email,
    id: account.id,
    name: account.name,
    needsReconnectSince: null,
    provider: "gmail",
    status: "usable",
    sync: sync(),
  };
}

export const accountHandlers = [
  http.get(`${api}/connected-accounts`, () =>
    json<ResponseConnectedAccounts>({
      data: { accounts: accounts.map(listed), syncStopped: false },
    }),
  ),

  http.get(`${api}/connected-accounts/providers`, () =>
    json<ResponseAccountProviders>({ data: { offered: ["gmail"] } }),
  ),

  http.post(`${api}/connected-accounts/google`, connectRefused),
  http.post(`${api}/connected-accounts/:id/reconnect`, connectRefused),

  http.post(`${api}/connected-accounts/:id/sync`, ({ params }) => {
    if (!accountOf(Number(params.id))) {
      return accountNotFound();
    }
    return json<ResponseAccountSync>({ data: sync() }, 202);
  }),

  http.patch(`${api}/connected-accounts/:id`, () => readOnly()),
  http.delete(`${api}/connected-accounts/:id`, () => readOnly()),
];
