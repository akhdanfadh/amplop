import { useEffect, useRef, useState, type ReactElement } from "react";
import { PencilIcon, TriangleAlertIcon } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import {
  getListAccountProvidersQueryKey,
  getListConnectedAccountsQueryKey,
  useConnectGmail,
  useDisconnectConnectedAccount,
  useReconnectConnectedAccount,
  useSyncConnectedAccount,
} from "@/api/generated/amplop";
import type {
  AccountSync,
  ListedAccount,
  ResponseAuthorization,
  ResponseConnectedAccounts,
} from "@/api/generated/model";
import { faultReference } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { accountDot, accountName } from "@/components/account-mark";
import { Address } from "@/components/address";
import { ConfirmDialog, type Failure } from "@/components/confirm-dialog";
import { tryAgainText } from "@/components/retry-button";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyTitle } from "@/components/ui/empty";
import { Tooltip, TooltipTrigger } from "@/components/ui/tooltip";
import { RequestError } from "@/components/request-error";
import { ResultLine } from "@/components/result-line";
import { SettingsList, SettingsRow } from "@/components/settings-list";
import { SettingsSection } from "@/components/settings-page";
import { When } from "@/components/when";
import { cn } from "@/lib/cn";
import { useFocusHome } from "@/lib/focus-home";
import { NameForm } from "./name-form";
import { checkLanded, syncNowRefresh, syncView, type SyncView } from "./sync";
import {
  alreadyDisconnectedNotice,
  checkedAtText,
  checkingText,
  checkNowText,
  connectText,
  disconnectedNotice,
  disconnectFailure,
  disconnectText,
  disconnectTitle,
  disconnectWords,
  emptyText,
  emptyTitle,
  failureWords,
  isAccountGone,
  notOfferedStep,
  notOfferedText,
  notOfferedTitle,
  openingGoogleText,
  reconnectText,
  renameText,
  runningText,
  sectionAbout,
  sectionTitle,
  startErrorMessage,
  syncNotice,
  syncWaitingText,
  upToDateAsOfText,
  upToDateText,
  type PageNotice,
} from "./text";

const conflict = 409;
const connectId = "connect-gmail";

/**
 * AccountList is the page's one section: the member's connected accounts,
 * oldest first as the server lists them, each with where its sync stands
 * and the actions its allowedActions offer, then Connect Gmail while
 * offered, i.e. the instance has a Google client; admin says whether the
 * member is an administrator, who can set one up. onNotice sets the page's
 * notice, undefined clearing it as an action starts; onSyncStarted runs
 * when the server accepts a Check now, so the page reads the list often.
 */
export function AccountList({
  accounts,
  offered,
  admin,
  onNotice,
  onSyncStarted,
}: {
  accounts: ListedAccount[];
  offered: boolean;
  admin: boolean;
  onNotice: (notice: PageNotice | undefined) => void;
  onSyncStarted: () => void;
}): ReactElement {
  const client = useQueryClient();
  // The account the dialog asks about, kept while it closes so its words
  // stay.
  const [confirming, setConfirming] = useState<ListedAccount>();
  const [dialogOpen, setDialogOpen] = useState(false);
  // Where focus goes once a disconnect took the row away: the next row's
  // pencil, else the previous row's, else Connect Gmail.
  const focusAfter = useRef<string>(undefined);
  // openGoogle goes with each mutate call rather than here: the hook's own
  // callbacks still run after the page has closed, and would take the member
  // to Google from wherever they went.
  const startOptions = { mutation: { gcTime: 0, onError: startFailed } };
  const connect = useConnectGmail(startOptions);
  const reconnect = useReconnectConnectedAccount(startOptions);
  const disconnect = useDisconnectConnectedAccount({
    mutation: {
      gcTime: 0,
      // The row goes at once, here rather than with the call, so it does
      // before onSettled's reread starts, which removing it would cancel
      // (TanStack Query runs the hook's callbacks before the call's).
      onSuccess: (_, { id }) => removeAccount(id),
      onError: async (err, { id }) => {
        // Gone before the member's disconnect reached it, e.g. from
        // another tab: what they asked for holds.
        if (isAccountGone(err)) await removeAccount(id);
      },
      // Every outcome, a lost answer included, is settled by the server's
      // list. Here, not with the call, so it runs even if the page closed.
      onSettled: () =>
        void client.invalidateQueries({ queryKey: getListConnectedAccountsQueryKey() }),
    },
  });
  // A successful start keeps the page locked while the browser leaves for
  // Google.
  const starting =
    connect.isPending || reconnect.isPending || connect.isSuccess || reconnect.isSuccess;
  const disconnectError =
    disconnect.error && !isAccountGone(disconnect.error) ? disconnect.error : null;
  const failure: Failure | undefined =
    disconnectError && confirming
      ? {
          message: disconnectFailure(disconnectError, accountName(confirming)),
          requestId: faultReference(disconnectError),
        }
      : undefined;
  const role = admin ? "admin" : "member";
  const words = confirming
    ? disconnectWords(accountName(confirming), confirming.status === "token-unreadable")
    : undefined;

  const resetConnect = connect.reset;
  const resetReconnect = reconnect.reset;

  // Why Reconnect failed is forgotten once the account works again, e.g.
  // reconnected in another tab, or it would come back when the account next
  // needs it.
  const worksAgain =
    reconnect.isError && accounts.find((a) => a.id === reconnect.variables.id)?.status === "usable";
  useEffect(() => {
    if (worksAgain) resetReconnect();
  }, [worksAgain, resetReconnect]);

  // So is why Connect Gmail failed once the button is gone, which hides it: it
  // would be drawn again as the button comes back, and the page would scroll
  // to it (RequestError).
  const connectGone = connect.isError && !offered;
  useEffect(() => {
    if (connectGone) resetConnect();
  }, [connectGone, resetConnect]);

  // Why Reconnect failed stays in its row while no account offers Reconnect,
  // and is forgotten as they do again: "not set up" would stand beside a
  // button that works. It goes by the accounts, not by offered, which is read
  // apart from them: by that one, it could drop a start under way.
  const reconnectOffered = accounts.some((a) => a.allowedActions.includes("reconnect"));
  useEffect(() => {
    if (reconnectOffered) resetReconnect();
  }, [reconnectOffered, resetReconnect]);

  useEffect(() => {
    // Back from Google can restore this page from the browser's memory as it
    // was left: locked, waiting for Google's page, with the list it had then.
    function unlock(event: PageTransitionEvent): void {
      if (!event.persisted) return;
      resetConnect();
      resetReconnect();
      void client.invalidateQueries({ queryKey: getListConnectedAccountsQueryKey() });
    }
    window.addEventListener("pageshow", unlock);
    return () => window.removeEventListener("pageshow", unlock);
  }, [resetConnect, resetReconnect, client]);

  // startFailed rereads what a refusal shows has changed.
  function startFailed(err: ApiError): void {
    // Gmail was offered when the page loaded; an administrator has removed
    // it since, which takes Connect away, and Reconnect from each account.
    if (err.status === conflict) {
      void client.invalidateQueries({ queryKey: getListAccountProvidersQueryKey() });
      void client.invalidateQueries({ queryKey: getListConnectedAccountsQueryKey() });
    }
    // The account was disconnected elsewhere: its row goes, so the page says it.
    if (isAccountGone(err)) {
      onNotice({ tone: "problem", text: startErrorMessage(err) });
      void client.invalidateQueries({ queryKey: getListConnectedAccountsQueryKey() });
    }
  }

  // begin clears what the page says of the last action, and why Connect Gmail
  // or Reconnect failed, as another starts. Why a Check now didn't start stays
  // in its own row.
  function begin(): void {
    connect.reset();
    reconnect.reset();
    onNotice(undefined);
  }

  function startConnect(): void {
    if (starting) return;
    begin();
    connect.mutate(undefined, { onSuccess: openGoogle });
  }

  function startReconnect(account: ListedAccount): void {
    if (starting) return;
    begin();
    reconnect.mutate({ id: account.id }, { onSuccess: openGoogle });
  }

  function askDisconnect(account: ListedAccount): void {
    begin();
    disconnect.reset();
    setConfirming(account);
    setDialogOpen(true);
  }

  function confirmDisconnect(): void {
    if (!confirming || disconnect.isPending) return;
    const account = confirming;
    const at = accounts.findIndex((a) => a.id === account.id);
    const next = accounts[at + 1] ?? accounts[at - 1];
    focusAfter.current = next ? renameId(next.id) : connectId;
    disconnect.mutate(
      { id: account.id },
      {
        onSuccess: () => {
          onNotice(disconnectedNotice(accountName(account)));
          setDialogOpen(false);
        },
        onError: (err) => {
          if (!isAccountGone(err)) return;
          onNotice(alreadyDisconnectedNotice(accountName(account)));
          setDialogOpen(false);
        },
      },
    );
  }

  // removeAccount takes the account with id out of the cached list at once,
  // even if the reread after it fails. A read already under way would put
  // it back as it lands, so it stops first.
  async function removeAccount(id: number): Promise<void> {
    await client.cancelQueries({ queryKey: getListConnectedAccountsQueryKey(), exact: true });
    client.setQueryData<ResponseConnectedAccounts>(getListConnectedAccountsQueryKey(), (list) =>
      list
        ? {
            ...list,
            data: { ...list.data, accounts: list.data.accounts.filter((a) => a.id !== id) },
          }
        : list,
    );
  }

  // Once Gmail is no longer offered, the words in the button's place say why.
  const connectFailure = offered ? startFailure(connect.error) : undefined;
  const connectButton = offered && (
    <Button
      id={connectId}
      type="button"
      isDisabled={starting && !connect.isPending && !connect.isSuccess}
      isPending={connect.isPending || connect.isSuccess}
      working={openingGoogleText}
      onPress={startConnect}
    >
      {connectText}
    </Button>
  );

  return (
    <SettingsSection
      title={sectionTitle}
      about={sectionAbout}
      home={() => (focusAfter.current ? document.getElementById(focusAfter.current) : null)}
    >
      {accounts.length === 0 ? (
        <Empty className="p-0">
          {/* No larger than the section's own heading above it. */}
          <EmptyTitle elementType="h3" className="text-base">
            {offered ? emptyTitle : notOfferedTitle}
          </EmptyTitle>
          <EmptyDescription>{offered ? emptyText : notOfferedStep[role]}</EmptyDescription>
          {connectButton && <EmptyContent>{connectButton}</EmptyContent>}
        </Empty>
      ) : (
        <>
          <SettingsList>
            {accounts.map((account) => (
              <AccountRow
                key={account.id}
                account={account}
                locked={starting}
                reconnecting={
                  (reconnect.isPending || reconnect.isSuccess) &&
                  reconnect.variables?.id === account.id
                }
                reconnectFailure={
                  !worksAgain && reconnect.variables?.id === account.id
                    ? startFailure(reconnect.error)
                    : undefined
                }
                onAction={begin}
                onNotice={onNotice}
                onSyncStarted={onSyncStarted}
                onReconnect={() => startReconnect(account)}
                onDisconnect={() => askDisconnect(account)}
              />
            ))}
          </SettingsList>
          {offered ? (
            connectButton
          ) : (
            <p className="text-muted-foreground">{notOfferedText[role]}</p>
          )}
        </>
      )}
      {connectFailure && (
        <RequestError
          errors={[{ message: connectFailure.message }]}
          requestId={connectFailure.requestId}
        />
      )}
      <ConfirmDialog
        isOpen={dialogOpen}
        onOpenChange={setDialogOpen}
        title={
          confirming && (
            <>
              {disconnectTitle.before}
              <AccountNameText account={confirming} after={disconnectTitle.after} />
            </>
          )
        }
        description={words?.description ?? ""}
        action={words?.action ?? disconnectText}
        working={words?.working ?? ""}
        tone="destructive"
        pending={disconnect.isPending}
        failure={failure}
        onConfirm={confirmDisconnect}
      />
    </SettingsSection>
  );
}

/**
 * startFailure returns why Connect Gmail or Reconnect could not open Google's
 * page, for where it was pressed: nothing for an account that is gone, which
 * the page says.
 */
function startFailure(err: ApiError | null): Failure | undefined {
  if (!err || isAccountGone(err)) return undefined;
  return { message: startErrorMessage(err), requestId: faultReference(err) };
}

/**
 * AccountRow is one account: its name, which the pencil opens a form for in
 * place, and one line on where it stands, then its actions, from its
 * allowedActions: Reconnect when amplop can't use it, else Check now unless a
 * sync is already moving, and Disconnect. While the form is open, only what an
 * action answered stands beside it. locked disables the actions while the page
 * leaves for Google, reconnecting marking this row's Reconnect as the cause,
 * and reconnectFailure is why it could not. onAction runs as an action
 * starts, onNotice reports a Check now of an account that is gone,
 * onSyncStarted its acceptance, and onReconnect and onDisconnect start those.
 */
function AccountRow({
  account,
  locked,
  reconnecting,
  reconnectFailure,
  onAction,
  onNotice,
  onSyncStarted,
  onReconnect,
  onDisconnect,
}: {
  account: ListedAccount;
  locked: boolean;
  reconnecting: boolean;
  reconnectFailure: Failure | undefined;
  onAction: () => void;
  onNotice: (notice: PageNotice) => void;
  onSyncStarted: () => void;
  onReconnect: () => void;
  onDisconnect: () => void;
}): ReactElement {
  const client = useQueryClient();
  const [editing, setEditing] = useState(false);
  // Why the last Check now didn't start, and the sync it was pressed against:
  // a newer outcome in the list takes its words away, and so does an account
  // that needs reconnecting, which has words of its own.
  const [refused, setRefused] = useState<{
    why: PageNotice;
    requestId?: string;
    before: AccountSync;
  }>();
  // The name's form as it closes, and Check now as a full sync starts, leave
  // focus to the pencil.
  const row = useRef<HTMLLIElement>(null);
  useFocusHome(row, () => document.getElementById(renameId(account.id)));
  const sync = useSyncConnectedAccount({
    mutation: {
      gcTime: 0,
      // Every outcome, a refusal included, is settled by the server's list.
      // Here, not with the call, so it runs even if the page closed.
      onSettled: () =>
        void client.invalidateQueries({ queryKey: getListConnectedAccountsQueryKey() }),
    },
  });
  // The sync a Check now was accepted against, until the list shows a
  // newer outcome or syncNowRefresh passes.
  const [waitingFor, setWaitingFor] = useState<AccountSync>();
  const timer = useRef<number>(undefined);
  const allowed = account.allowedActions;
  // The form takes the place of the status line and the actions too, or
  // Disconnect would stand right under its Cancel, and "Up to date" would read
  // as the answer to its Save.
  const renaming = editing && allowed.includes("rename");
  const usable = account.status === "usable";
  const view = syncView(account.sync);
  // Whether the list shows the outcome of the Check now it waits for.
  const landed = waitingFor !== undefined && checkLanded(account.sync, waitingFor);
  const waiting = waitingFor !== undefined && !landed;
  const checking = sync.isPending || waiting;
  // An account amplop can't use needs its permission again, which Reconnect
  // gives; a sync waiting or copying needs no start.
  const showSync =
    allowed.includes("sync") &&
    usable &&
    (checking || (view.kind !== "waiting" && view.kind !== "running"));
  const showReconnect = allowed.includes("reconnect") && !usable;
  const name = accountName(account);
  const nameId = accountNameId(account);

  // Forgotten, not hidden, or it would come back, e.g. once the account was
  // reconnected in another tab.
  if (refused && (!usable || checkLanded(account.sync, refused.before))) setRefused(undefined);

  useEffect(() => () => window.clearTimeout(timer.current), []);

  function check(): void {
    if (checking) return;
    onAction();
    setRefused(undefined);
    const before = account.sync;
    sync.mutate(
      { id: account.id },
      {
        // The answer's sync state is not written into the list: the server
        // read it before the request was saved, so it can be older than a
        // list read that lands first. The list read after it shows it.
        onSuccess: () => {
          onSyncStarted();
          setWaitingFor(before);
          // The last check's timer would end this wait early.
          window.clearTimeout(timer.current);
          // As long as the page reads the list often after it.
          timer.current = window.setTimeout(() => setWaitingFor(undefined), syncNowRefresh);
        },
        onError: (err) => {
          // Its row goes, so the page says it.
          if (isAccountGone(err)) onNotice(syncNotice(err, name));
          else setRefused({ why: syncNotice(err, name), requestId: faultReference(err), before });
        },
      },
    );
  }

  return (
    <SettingsRow
      ref={row}
      actionsAt="below"
      actions={
        !renaming && (
          <>
            {showSync && (
              <Button
                type="button"
                variant="outline"
                isDisabled={locked}
                aria-describedby={nameId}
                isPending={checking}
                working={checkingText}
                onPress={check}
              >
                {view.kind === "failed" ? tryAgainText : checkNowText}
              </Button>
            )}
            {showReconnect && (
              <Button
                type="button"
                isDisabled={locked && !reconnecting}
                aria-describedby={nameId}
                isPending={reconnecting}
                working={openingGoogleText}
                onPress={onReconnect}
              >
                {reconnectText}
              </Button>
            )}
            {allowed.includes("disconnect") && (
              <Button
                type="button"
                variant="destructive"
                aria-describedby={nameId}
                isDisabled={locked}
                onPress={onDisconnect}
              >
                {disconnectText}
              </Button>
            )}
          </>
        )
      }
      below={
        <>
          <ResultLine tone={refused?.why.tone}>
            {refused?.why.tone !== "problem" && refused?.why.text}
          </ResultLine>
          <RequestError
            errors={refused?.why.tone === "problem" ? [{ message: refused.why.text }] : []}
            requestId={refused?.requestId}
          />
          <RequestError
            errors={reconnectFailure ? [{ message: reconnectFailure.message }] : []}
            requestId={reconnectFailure?.requestId}
          />
        </>
      }
    >
      {renaming ? (
        <div className="flex flex-col gap-3">
          {/* Which account this is, while its name is in the field: the
              address, which a rename never changes. */}
          <p className="flex min-w-0 items-start gap-1.5 font-medium">
            <AccountDot account={account} />
            <span className="min-w-0 wrap-anywhere">
              <Address email={account.email} />
            </span>
          </p>
          <NameForm account={account} onClose={() => setEditing(false)} />
        </div>
      ) : (
        <NameLine
          account={account}
          renamable={allowed.includes("rename")}
          locked={locked}
          onRename={() => {
            onAction();
            setEditing(true);
          }}
        />
      )}
      {!renaming && (
        <p className="text-sm text-muted-foreground">
          <StatusLine account={account} view={view} reconnectable={showReconnect} />
        </p>
      )}
    </SettingsRow>
  );
}

/**
 * accountNameId returns the id of account's name in its row, or of its address
 * until it has one.
 */
const accountNameId = (account: ListedAccount): string => `account-name-${account.id}`;

/**
 * NameLine is account's name, its address until it has one, wrapping,
 * followed by the pencil that renames it while renamable, disabled while
 * locked, then its badge, and its address under a chosen name.
 */
function NameLine({
  account,
  renamable,
  locked,
  onRename,
}: {
  account: ListedAccount;
  renamable: boolean;
  locked: boolean;
  onRename: () => void;
}): ReactElement {
  const nameId = accountNameId(account);
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <p className="flex min-w-0 items-start gap-1.5 font-medium">
          <AccountDot account={account} />
          {/* The whole name, wrapping: this page is where the member tells
              the accounts apart. The pencil follows its last word, so it
              stays beside a name of several lines. */}
          <span className="min-w-0 wrap-anywhere">
            <span id={nameId}>{account.name ?? <Address email={account.email} />}</span>
            {renamable && (
              <>
                {" "}
                <TooltipTrigger>
                  <Button
                    id={renameId(account.id)}
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    aria-label={`${renameText} ${account.email}`}
                    // Read with a chosen name, so a rename is heard on
                    // return; the address is already in its name.
                    aria-describedby={account.name === null ? undefined : nameId}
                    // Its line keeps the text's height, 32 px on a mouse
                    // and 44 px on touch.
                    className="-my-1.5 ml-0.5 align-middle text-muted-foreground pointer-coarse:-my-3"
                    isDisabled={locked}
                    onPress={onRename}
                  >
                    <PencilIcon aria-hidden="true" />
                  </Button>
                  <Tooltip>{renameText}</Tooltip>
                </TooltipTrigger>
              </>
            )}
          </span>
        </p>
        {account.status !== "usable" && (
          <StatusBadge tone="warning" icon={TriangleAlertIcon}>
            Needs reconnecting
          </StatusBadge>
        )}
      </div>
      {account.name !== null && (
        <p className="text-sm text-muted-foreground">
          <Address email={account.email} />
        </p>
      )}
    </div>
  );
}

/**
 * AccountDot is account's colour dot at the start of a line of text, on
 * its first line's centre however many lines the text takes.
 */
function AccountDot({ account }: { account: ListedAccount }): ReactElement {
  return (
    <span
      aria-hidden="true"
      className={cn("mt-1.5 size-2 shrink-0 rounded-full", accountDot(account.color))}
    />
  );
}

/**
 * AccountNameText is account's name in a sentence, e.g. a dialog's title,
 * followed by after, e.g. "?": its chosen name, else its address, wrapping
 * at its seams with after kept on its last line; never translated.
 */
function AccountNameText({
  account,
  after,
}: {
  account: ListedAccount;
  after: string;
}): ReactElement {
  return account.name === null ? (
    <Address email={account.email} after={after} />
  ) : (
    <>
      <span translate="no">{account.name}</span>
      {after}
    </>
  );
}

/**
 * StatusLine says where account stands: why amplop can't use it, with the
 * fix while reconnectable, else where its sync, view, stands.
 */
function StatusLine({
  account,
  view,
  reconnectable,
}: {
  account: ListedAccount;
  view: SyncView;
  reconnectable: boolean;
}): ReactElement {
  const reconnect = reconnectable && " Reconnect and choose the same account.";
  if (account.status === "token-unreadable")
    return <>amplop can no longer use the access it saved for this account.{reconnect}</>;
  if (account.status === "needs-reconnect") {
    if (account.needsReconnectSince === null)
      return <>Google stopped accepting amplop&apos;s access to this account.{reconnect}</>;
    return (
      <>
        Google stopped accepting amplop&apos;s access to this account on{" "}
        <When iso={account.needsReconnectSince} show="day" />.{reconnect}
      </>
    );
  }
  if (view.kind === "waiting") return <>{syncWaitingText}</>;
  if (view.kind === "running") return <>{runningText(view.messagesSoFar)}</>;
  if (view.kind === "failed") {
    const words = failureWords(view.failure, view.status);
    return (
      <>
        {words.before} <When iso={view.failedAt} show="time-today" />
        {words.after}
        {view.upToDateAt !== null && (
          <>
            {" "}
            {upToDateAsOfText} <When iso={view.upToDateAt} show="time-today" />.
          </>
        )}
      </>
    );
  }
  if (view.checkedAt === null) return <>{upToDateText}</>;
  return (
    <>
      {checkedAtText} <When iso={view.checkedAt} show="time-today" />.
    </>
  );
}

/**
 * openGoogle sends this tab to Google's consent page from result, which
 * returns to this page with the outcome.
 *
 * DESIGN: the same tab, not a popup: a popup must open within the click or a
 * blocker stops it, so it needs this as a fallback anyway; the opener can't
 * rely on window.opener under Google's cross-origin opener policy, nor tell a
 * closed popup; and a phone turns a popup into a tab. The same tab already
 * comes back to this page with the outcome and a fresh list.
 */
function openGoogle(result: ResponseAuthorization): void {
  // The address comes from amplop's own server, which also serves this app,
  // so it is trusted as the app's code is.
  window.location.assign(result.data.url);
}

/**
 * renameId returns the id of the pencil that renames accountId.
 */
function renameId(accountId: number): string {
  return `rename-${accountId}`;
}
