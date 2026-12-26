import { useEffect, useMemo, useRef, useState, type ReactElement, type ReactNode } from "react";
import { Collection } from "react-aria-components";
import { useListConnectedAccounts } from "@/api/generated/amplop";
import type { ListedAccount } from "@/api/generated/model";
import { userMessage } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import { useTopBarSlot } from "@/components/top-bar-slot";
import { ReadError } from "@/components/read-error";
import { Empty, EmptyDescription, EmptyTitle } from "@/components/ui/empty";
import {
  GridList,
  GridListEnd,
  GridListSection,
  GridListSectionHeader,
} from "@/components/ui/grid-list";
import { useKeptSignedOut } from "@/api/session-end";
import { useToday } from "@/features/mail/conversations/dates";
import { Placeholder } from "@/features/mail/conversations/list";
import { useRowSize } from "@/features/mail/conversations/list-state";
import { MailPanes, paneTitles } from "@/features/mail/conversations/panes";
import { createOpenStore, headingHeight } from "@/features/mail/conversations/row";
import { useLayout } from "@/hooks/use-layout";
import { canHoldFocus, useFocusHome } from "@/lib/focus-home";
import { useOutbox } from "./outbox";
import { OutboxRow } from "./row";
import {
  outboxEmptyText,
  outboxEmptyTitle,
  outboxEnd,
  outboxFailed,
  outboxListName,
  outboxName,
  outboxSections,
  outboxStale,
} from "./text";

/**
 * OutboxPage is the Outbox: its list of the member's messages beside
 * reader, the reading pane, as a place's mail. openId is the message reader
 * holds; pane says what was opened: the list, with nothing in the reading
 * pane, or the reader.
 *
 * DESIGN: no search box and no picking: search finds mail, which these
 * messages are not until Gmail has them, and the Outbox has no action on
 * several messages at once.
 */
export function OutboxPage({
  openId,
  pane,
  reader,
}: {
  openId: string | undefined;
  pane: "list" | "reader";
  reader: ReactNode;
}): ReactElement {
  const page = useRef<HTMLDivElement>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);
  // As PlacePage's: the list; with none, the heading; with the list hidden on
  // a phone, the reading pane's title.
  useFocusHome(page, () => {
    const grid = page.current?.querySelector<HTMLElement>("[role=grid]");
    const titles = page.current?.querySelectorAll<HTMLElement>(paneTitles) ?? [];
    return [grid, headingRef.current, ...titles].find(canHoldFocus) ?? null;
  });
  const { inBar, put } = useTopBarSlot();
  // On a phone the open message has its own bar, so the heading leaves the
  // top bar to the logo.
  const hidden = useLayout() === "phone" && pane === "reader";
  const heading = (
    <h1
      ref={headingRef}
      id="outbox-heading"
      tabIndex={-1}
      className="truncate text-lg font-semibold"
    >
      {outboxName}
    </h1>
  );

  return (
    <div ref={page} className="flex min-h-0 flex-1 flex-col">
      <MailPanes
        pane={pane}
        list={
          <main className="flex h-full flex-col" aria-labelledby="outbox-heading">
            {!hidden && put(heading)}
            {!inBar && (
              // A place's header's size (place-page.tsx), without its buttons.
              <header className="flex min-h-12 items-center border-b py-2 pr-2 pl-4">
                {heading}
              </header>
            )}
            <OutboxList openId={openId} />
          </main>
        }
        reader={reader}
      />
    </div>
  );
}

/**
 * OutboxList lists the member's messages from amplop in two sections, those
 * not sent yet (the API's outstanding) and those done, in the order the API
 * lists them, each opening in the reading pane. An empty section is left
 * out. openId is the message the pane shows.
 *
 * DESIGN: a reread sets no aria-busy, only the first load's placeholder: the
 * list is read again every 2 s while a message is being sent, and marking
 * each read busy would make screen readers hold back or restart it.
 */
function OutboxList({ openId }: { openId: string | undefined }): ReactElement {
  const list = useOutbox();
  const failure = useReadFailure(list);
  const accounts = useListConnectedAccounts();
  const now = useToday();
  const { size: rowSize, probe } = useRowSize();
  const [openStore] = useState(() => createOpenStore(openId));
  useEffect(() => openStore.set(openId), [openStore, openId]);
  const accountList = accounts.data?.data.accounts;
  const accountsById = useMemo(
    () => new Map<number, ListedAccount>(accountList?.map((a) => [a.id, a])),
    [accountList],
  );
  const ringed = (accountList?.length ?? 0) > 1;
  // A page kept signed out to copy from (watchSessionEnd): its banner says
  // why nothing refreshes, so the list keeps what it read and says nothing
  // more (web/AGENTS.md "Reading and writing data").
  const keptSignedOut = useKeptSignedOut();

  const messages = list.data?.data.messages;
  if (!messages && failure.error)
    return (
      <div className="p-4">
        <ReadError message={`${outboxFailed} ${userMessage(failure.error)}`} failure={failure} />
      </div>
    );
  if (!messages) return <Placeholder />;
  // A failed reread keeps what was read, even an empty list, saying it may
  // be out of date.
  const stale = failure.error && !keptSignedOut && (
    <div className="border-b p-4">
      <ReadError message={`${outboxStale} ${userMessage(failure.error)}`} failure={failure} />
    </div>
  );
  if (messages.length === 0)
    return (
      <>
        {stale}
        <Empty className="px-4">
          <EmptyTitle>{outboxEmptyTitle}</EmptyTitle>
          <EmptyDescription>{outboxEmptyText}</EmptyDescription>
        </Empty>
      </>
    );

  // The API lists outstanding messages first; each section keeps its order.
  const sections = [
    {
      id: "outstanding",
      name: outboxSections.outstanding,
      messages: messages.filter((message) => message.outstanding),
    },
    {
      id: "done",
      name: outboxSections.done,
      messages: messages.filter((message) => !message.outstanding),
    },
  ].filter((section) => section.messages.length > 0);

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      {/* 1 rem square, so the rows follow the browser's text size. */}
      <span
        ref={probe}
        aria-hidden="true"
        className="pointer-events-none invisible absolute size-4"
      />
      {stale}
      <GridList
        aria-label={outboxListName}
        rowSize={rowSize}
        headingSize={headingHeight()}
        className="min-h-0 flex-1"
      >
        {sections.map((section) => (
          <GridListSection key={section.id} id={section.id}>
            <GridListSectionHeader>{section.name}</GridListSectionHeader>
            <Collection items={section.messages} dependencies={[now, accountsById, ringed]}>
              {(message) => {
                const account = accountsById.get(message.connectedAccountId);
                return (
                  <OutboxRow
                    message={message}
                    account={
                      account && { color: account.color, email: account.email, name: account.name }
                    }
                    ringed={ringed}
                    openStore={openStore}
                    now={now}
                  />
                );
              }}
            </Collection>
          </GridListSection>
        ))}
        <GridListEnd>{outboxEnd}</GridListEnd>
      </GridList>
    </div>
  );
}
