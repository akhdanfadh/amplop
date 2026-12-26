import type { ReactElement } from "react";
import { useNavigate, useRouter } from "@tanstack/react-router";
import { ArrowLeftIcon } from "lucide-react";
import { useListConnectedAccounts } from "@/api/generated/amplop";
import { userMessage } from "@/api/problem";
import { AccountMark, accountName } from "@/components/account-mark";
import { ReadError } from "@/components/read-error";
import { RoutePending, StatePage } from "@/components/route-states";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipTrigger } from "@/components/ui/tooltip";
import { useToday } from "@/features/mail/conversations/dates";
import { backToList, subjectText } from "@/features/mail/conversations/text";
import { OpenMessage } from "@/features/mail/messages/open-message";
import { ReadingPane } from "@/features/mail/messages/reading-pane";
import type { MessageContent } from "@/features/mail/messages/view";
import { useLayout } from "@/hooks/use-layout";
import { useCompose } from "./compose-store";
import { messageContent, messageHead } from "./message";
import { MessageGone } from "./message-gone";
import { useOutgoingMessage, type OutgoingMessageRead } from "./outbox";
import { MessageStatus } from "./status";
import { messageStatusStale, sentFrom } from "./text";

const notFound = 404;

export const messageFailedTitle = "Couldn't load this message";

/**
 * OutgoingReader is the Outbox's reading pane for the message id: as a
 * conversation's, a toolbar with Back on a phone, the subject and the
 * sending account, then the status in a card with what the member can do
 * next, then the message, open. All but the message's text is drawn from the
 * list's row at once, and stays when the text can't be read. What replaces a
 * message that is gone or can't be read has a title too, for the keyboard to
 * start at. valid false means id is no message's ID, which is never read.
 */
export function OutgoingReader({ id, valid }: { id: string; valid: boolean }): ReactElement {
  const navigate = useNavigate();
  const router = useRouter();
  const phone = useLayout() === "phone";
  const today = useToday();
  const compose = useCompose().store;
  const read = useOutgoingMessage(id, { enabled: valid });
  // What the message offers depends on its member's accounts.
  const accounts = useListConnectedAccounts();
  const { summary, message } = read;
  // What may leave the status out of date: with no text yet, only the list.
  const stale = message ? read : read.listFailure;
  const accountList = accounts.data?.data.accounts;
  const account = accountList?.find((a) => a.id === summary?.connectedAccountId);

  // Back returns to the list the member came from, as the phone's own back
  // does, when a row of it opened the message; one opened another way,
  // e.g. from the compose window, goes to the Outbox (useAct).
  const goBack = () => {
    if (router.state.location.state.fromList) router.history.back();
    else void navigate({ to: "/mail/outbox", replace: true });
  };

  // An arrow alone, as the conversation's (Reader); on a phone it
  // is the only way back to the list, so every state below keeps it.
  const back = phone && (
    <TooltipTrigger>
      <Button
        variant="ghost"
        size="icon"
        onPress={goBack}
        aria-label={backToList}
        className="-ml-2"
      >
        <ArrowLeftIcon aria-hidden="true" />
      </Button>
      <Tooltip>{backToList}</Tooltip>
    </TooltipTrigger>
  );
  // Also one that goes while it is open.
  const gone = !valid || read.contentFailure.error?.status === notFound;
  if (gone || !summary)
    return (
      <>
        {back && <div className="flex min-h-12 items-center px-4">{back}</div>}
        {gone ? (
          <MessageGone />
        ) : read.contentFailure.error && !read.listPending ? (
          <StatePage title={messageFailedTitle}>
            <ReadError
              message={userMessage(read.contentFailure.error)}
              failure={read}
              placement="whole-page"
            />
          </StatePage>
        ) : (
          // The list doesn't hold it, e.g. one past the newest 50, or hasn't
          // loaded, and one of the two reads can still bring it.
          <RoutePending moment="pane" />
        )}
      </>
    );

  return (
    <>
      <title>{`${subjectText(summary.subject)} - amplop`}</title>
      <ReadingPane
        // A new message starts afresh: focus, and an earlier Send again's
        // result.
        key={summary.id}
        title={subjectText(summary.subject)}
        byline={
          account ? (
            <AccountMark color={account.color} name={accountName(account)} />
          ) : (
            // Its account was disconnected since, or is still loading.
            <span translate="no" className="truncate">
              {summary.from}
            </span>
          )
        }
        back={back}
      >
        <div className="flex flex-col gap-4">
          {/* A kept message may show a status that has moved on since. */}
          {stale.error && (
            <ReadError
              message={`${messageStatusStale} ${userMessage(stale.error)}`}
              failure={stale}
            />
          )}
          <MessageStatus
            look="pane"
            message={summary}
            accounts={accountList}
            onEdit={message && (() => compose.open(message))}
            onSentAgain={(copy) =>
              void navigate({
                to: "/mail/outbox/$id",
                params: { id: copy.id },
                // The copy takes the message's place, as choosing another
                // row does, keeping how Back returns to the list.
                replace: true,
                state: (left) => ({ fromList: left.fromList }),
              })
            }
          />
          <OpenMessage
            head={messageHead(summary)}
            account={
              account && { name: accountName(account), email: account.email, color: account.color }
            }
            accountLabel={sentFrom}
            today={today}
            content={contentOf(read)}
          />
        </div>
      </ReadingPane>
    </>
  );
}

/**
 * contentOf returns the text of the message read as the message view shows it:
 * once read, or that it is loading or could not be read.
 */
function contentOf({ message, contentFailure }: OutgoingMessageRead): MessageContent {
  if (message) return messageContent(message);
  const { error, retrying, retry } = contentFailure;
  return error ? { status: "error", error, retrying, retry } : { status: "pending" };
}
