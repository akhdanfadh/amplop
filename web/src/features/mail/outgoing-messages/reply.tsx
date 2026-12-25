import {
  createContext,
  use,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
} from "react";
import { ReplyAllIcon, ReplyIcon } from "lucide-react";
import * as z from "zod";
import { useListConnectedAccounts } from "@/api/generated/amplop";
import type { ListedAccount, OutgoingMessage } from "@/api/generated/model";
import { userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { ReadError } from "@/components/read-error";
import { isSessionEnded } from "@/api/session";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipTrigger } from "@/components/ui/tooltip";
import { useFocusHome } from "@/lib/focus-home";
import { useOutgoingMessage } from "./outbox";
import {
  othersReceived,
  replyDefaults,
  type AnsweredMessage,
  type ReplyMode,
  type ReplyValues,
} from "./reply-defaults";
import { ReplyEditor } from "./reply-editor";
import { MessageStatus } from "./status";
import {
  accountsUnreadable,
  notAnswerable,
  readErrorMessage,
  replyLabels,
  replyStatusStale,
} from "./text";

const notFound = 404;

/**
 * A message's ID, which the client puts in the API's path as is.
 */
const messageId = z.uuid();

/**
 * An open editor: its mode, what it starts with, the message it answers,
 * a number that gives each editor its own form and Idempotency-Key, and
 * for Edit and send, the refused reply it sends again with edits.
 *
 * DESIGN: the message is fixed when it opens: a newer last message, synced
 * while the member types, must not turn the reply into an answer to
 * another message.
 */
type Editor = {
  mode: ReplyMode;
  initial: ReplyValues;
  answered: AnsweredMessage;
  serial: number;
  edit?: OutgoingMessage;
};

/**
 * A Reply button: the message it answers, its mode, and whether it is in
 * that message's header or after the last message.
 */
type Opener = { messageId: string; mode: ReplyMode; place: "header" | "bottom" };

/**
 * A saved reply whose status shows, and the message it answers, which its
 * Edit and send answers again.
 */
type Sent = { id: string; answered: AnsweredMessage };

/**
 * What a conversation's reply pieces share: the member's accounts as
 * read, the one editor and the last sent reply, and what opens or closes
 * them.
 */
type Reply = {
  accounts: ListedAccount[] | undefined;
  /**
   * The accounts read's failure, other than a 401.
   */
  readError: ApiError | null;
  /**
   * Whether the accounts read is being tried again.
   */
  retrying: boolean;
  /**
   * Tries the accounts read again.
   */
  retry: () => void;
  editor: Editor | null;
  sent: Sent | null;
  open: (answered: AnsweredMessage, mode: ReplyMode, initial?: ReplyValues) => void;
  edit: (reply: OutgoingMessage, answered: AnsweredMessage) => void;
  setSent: (sent: Sent) => void;
  discard: () => void;
  /**
   * The bottom's Reply, which takes focus back when the bottom's button that
   * opened the editor is gone.
   */
  bottomReplyId: string;
  /**
   * What takes focus as the editor goes.
   */
  home: () => HTMLElement | null;
};

/**
 * The last reply's status, which takes focus after Send: a page shows one
 * conversation, so one.
 */
const replyStatusId = "reply-status";

const ReplyContext = createContext<Reply | null>(null);

/**
 * useReply returns what the conversation's ReplyProvider shares.
 */
function useReply(): Reply {
  const reply = use(ReplyContext);
  if (!reply) throw new Error("reply pieces need a ReplyProvider around the conversation");
  return reply;
}

/**
 * useAnswered returns the message the open editor answers, or null, so the
 * conversation keeps that message unfolded, and its place once it has gone.
 */
export function useAnswered(): AnsweredMessage | null {
  return use(ReplyContext)?.editor?.answered ?? null;
}

/**
 * ReplyProvider holds a conversation's one reply editor: which message it
 * answers, in which mode, and the last reply sent, for the pieces the
 * conversation places: MessageReplyActions in each message's header,
 * ReplyEditorSlot under each message, and ConversationReply after the last.
 *
 * DESIGN: one editor per conversation. While it is open every Reply
 * button hides, as the bottom's always did, so a second Reply never
 * replaces typed text; the editor never moves once open, which would
 * remount it and lose its text and Idempotency-Key.
 */
export function ReplyProvider({ children }: { children: ReactNode }): ReactElement {
  const read = useListConnectedAccounts();
  const accounts = read.data?.data.accounts;
  const serial = useRef(0);
  const bottomReplyId = useId();
  // Which Reply button opened the editor, by its message, mode, and place
  // (a header or the bottom), which takes focus back on Discard.
  const opener = useRef<Opener | null>(null);
  const [editor, setEditor] = useState<Editor | null>(null);
  const [sent, setSent] = useState<Sent | null>(null);
  // An ended session, which the session-end rule answers (watchSessionEnd).
  const expired = isSessionEnded(read.error);

  // The fields used, not the read itself, a new object each render.
  const { error: readError, isFetching: retrying, refetch } = read;
  const value = useMemo<Reply>(() => {
    // open shows the editor in mode answering answered, starting with
    // initial, or with the defaults for that message; with refused, it
    // sends that reply again with the member's edits.
    function open(
      answered: AnsweredMessage,
      mode: ReplyMode,
      initial?: ReplyValues,
      refused?: OutgoingMessage,
    ): void {
      if (!accounts) return;
      const button = document.activeElement;
      const place = button instanceof HTMLElement ? button.dataset.replyPlace : undefined;
      opener.current =
        place === "header" || place === "bottom" ? { messageId: answered.id, mode, place } : null;
      serial.current++;
      setEditor({
        mode,
        initial: initial ?? replyDefaults(answered, mode, accounts),
        answered,
        serial: serial.current,
        edit: refused,
      });
    }

    // edit opens an editor with the content of reply, a refused one that
    // answered answered, which sends it again with the member's edits, from
    // its own account.
    function edit(reply: OutgoingMessage, answered: AnsweredMessage): void {
      open(
        answered,
        "reply",
        {
          connectedAccountId: reply.connectedAccountId,
          to: reply.to,
          cc: reply.cc,
          bcc: reply.bcc,
          body: reply.body,
        },
        reply,
      );
    }

    // home returns the Reply that opened the editor, found again as those
    // hid while it was open; its message may have folded meanwhile. Where no
    // Reply is remembered, after Send or when Edit and send opened the
    // editor, it is the reply's status; else the bottom's Reply, e.g. when a
    // newer message took the pressed one's place. Null when it was a
    // header's and has gone: the row the editor was in then gives its own,
    // where the bottom's Reply may be far away.
    function home(): HTMLElement | null {
      const pressed = opener.current;
      const again = [...document.querySelectorAll<HTMLElement>("[data-reply-for]")].find(
        (button) =>
          button.dataset.replyFor === pressed?.messageId &&
          button.dataset.replyMode === pressed?.mode &&
          button.dataset.replyPlace === pressed?.place,
      );
      if (!again && pressed?.place === "header") return null;
      const status = pressed ? null : document.getElementById(replyStatusId);
      return again ?? status ?? document.getElementById(bottomReplyId);
    }

    return {
      accounts,
      readError: expired ? null : readError,
      retrying,
      retry: () => void refetch(),
      editor,
      sent,
      open,
      edit,
      setSent: (next) => {
        // The status takes focus now, not the button the editor came from.
        opener.current = null;
        setSent(next);
        setEditor(null);
      },
      discard: () => setEditor(null),
      bottomReplyId,
      home,
    };
  }, [accounts, expired, readError, retrying, refetch, editor, sent, bottomReplyId]);
  return <ReplyContext value={value}>{children}</ReplyContext>;
}

/**
 * MessageReplyActions is a message's own Reply, and Reply all when someone
 * else received it, as icon buttons in its header; both hide while the
 * conversation's editor is open.
 */
export function MessageReplyActions({ message }: { message: AnsweredMessage }): ReactNode {
  const { accounts, editor, open } = useReply();
  if (!accounts || editor || !messageId.safeParse(message.id).success) return null;
  return (
    <>
      <IconAction
        label={replyLabels.reply}
        messageId={message.id}
        mode="reply"
        onPress={() => open(message, "reply")}
      >
        <ReplyIcon />
      </IconAction>
      {othersReceived(message, accounts) && (
        <IconAction
          label={replyLabels["reply-all"]}
          messageId={message.id}
          mode="reply-all"
          onPress={() => open(message, "reply-all")}
        >
          <ReplyAllIcon />
        </IconAction>
      )}
    </>
  );
}

/**
 * IconAction is a header's icon button, named by its tooltip, which opens
 * the editor answering messageId in mode.
 */
function IconAction({
  label,
  messageId: id,
  mode,
  onPress,
  children,
}: {
  label: string;
  messageId: string;
  mode: ReplyMode;
  onPress: () => void;
  children: ReactNode;
}): ReactElement {
  return (
    <TooltipTrigger>
      {/* Its 32 px box overhangs the header's 20 px line, not taller; on
          touch too, where ::before grows its target to 44 px instead of
          the box, so the line keeps its height. Its own colour, the same
          on every line it sits on. */}
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={label}
        data-reply-for={id}
        data-reply-mode={mode}
        data-reply-place="header"
        className="relative -my-1.5 text-foreground pointer-coarse:size-8 pointer-coarse:before:absolute pointer-coarse:before:-inset-1.5"
        onPress={onPress}
      >
        {children}
      </Button>
      <Tooltip>{label}</Tooltip>
    </TooltipTrigger>
  );
}

/**
 * ReplyEditorSlot shows the conversation's editor right below the message
 * with messageId, when it answers that message: inline on every screen,
 * so an earlier message stays a scroll away while the member writes.
 *
 * DESIGN: not a full-screen editor on a phone, as a new message's is:
 * without saved drafts, checking an earlier message would cost the text.
 */
export function ReplyEditorSlot({ messageId: id }: { messageId: string }): ReactNode {
  const reply = useReply();
  const { editor } = reply;
  if (!editor || editor.answered.id !== id) return null;
  return <EditorForm reply={reply} editor={editor} />;
}

/**
 * EditorForm is the open editor's form.
 */
function EditorForm({ reply, editor }: { reply: Reply; editor: Editor }): ReactElement | null {
  const box = useRef<HTMLDivElement>(null);
  useFocusHome(box, reply.home);
  if (!reply.accounts) return null;
  return (
    <div ref={box} className="px-2 pb-3">
      <ReplyEditor
        key={editor.serial}
        answeredId={editor.answered.id}
        mode={editor.mode}
        accounts={reply.accounts}
        receiving={reply.accounts.find((account) => account.id === editor.answered.accountId)}
        initial={editor.initial}
        edit={editor.edit}
        onSent={(sent) => reply.setSent({ id: sent.id, answered: editor.answered })}
        onDiscard={reply.discard}
      />
    </div>
  );
}

/**
 * ConversationReply is the bottom of a conversation: Reply and Reply all
 * (when someone else received message), which open the editor answering
 * message, the conversation's last; once sent, the reply's status, where
 * the reply will land, until the member replies again.
 */
export function ConversationReply({ message }: { message: AnsweredMessage }): ReactElement {
  const reply = useReply();
  const { accounts, editor, sent } = reply;
  const box = useRef<HTMLDivElement>(null);
  // Not reply.home: a control here has nothing to do with the Reply that last
  // opened the editor, which may be far up.
  useFocusHome(
    box,
    () => document.getElementById(replyStatusId) ?? document.getElementById(reply.bottomReplyId),
  );

  // Anything else, e.g. ../ segments, would reach another path of the API.
  if (!messageId.safeParse(message.id).success)
    return <p className="text-sm text-muted-foreground">{notAnswerable}</p>;

  if (!accounts) {
    if (reply.readError)
      return (
        <ReadError
          message={`${accountsUnreadable} ${userMessage(reply.readError)}`}
          error={reply.readError}
          retrying={reply.retrying}
          onRetry={reply.retry}
        />
      );
    return <output className="text-sm text-muted-foreground">Loading...</output>;
  }

  return (
    <div ref={box} className="flex flex-col gap-4">
      {sent && !editor && (
        <ReplyStatus
          key={sent.id}
          id={sent.id}
          onEdit={(outgoing) => reply.edit(outgoing, sent.answered)}
          onSentAgain={(copy) => reply.setSent({ id: copy.id, answered: sent.answered })}
        />
      )}
      {!editor && (
        <div className="flex flex-wrap gap-3">
          <Button
            id={reply.bottomReplyId}
            variant="outline"
            data-reply-for={message.id}
            data-reply-mode="reply"
            data-reply-place="bottom"
            onPress={() => reply.open(message, "reply")}
          >
            {replyLabels.reply}
          </Button>
          {othersReceived(message, accounts) && (
            <Button
              variant="outline"
              data-reply-for={message.id}
              data-reply-mode="reply-all"
              data-reply-place="bottom"
              onPress={() => reply.open(message, "reply-all")}
            >
              {replyLabels["reply-all"]}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

/**
 * ReplyStatus shows how the send of the reply id goes, its status from the
 * Outbox's read (useOutgoingMessage), with what the member can do next.
 * onEdit receives a refused reply to edit into a new one; onSentAgain
 * receives the copy a Send again saved.
 */
function ReplyStatus({
  id,
  onEdit,
  onSentAgain,
}: {
  id: string;
  onEdit: (reply: OutgoingMessage) => void;
  onSentAgain: (copy: OutgoingMessage) => void;
}): ReactElement {
  const read = useOutgoingMessage(id);
  const accounts = useListConnectedAccounts();
  const reply = read.message;
  const gone = read.error?.status === notFound;

  return (
    <section
      id={replyStatusId}
      tabIndex={-1}
      aria-label="Your reply"
      className="flex flex-col rounded-lg border bg-card"
    >
      {reply && !gone && (
        // The compose window's summary, in the card the Outbox's pane draws
        // it in, so one status reads the same wherever it shows.
        <MessageStatus
          message={reply}
          accounts={accounts.data?.data.accounts}
          onSentAgain={onSentAgain}
          onEdit={() => onEdit(reply)}
          look="window"
        />
      )}
      {/* A failed read without data, or a gone reply, replaces the status;
          a failed reread keeps it, saying it may have moved on, as the
          Outbox's page does. Polling stops on a failure; Try again restarts it. */}
      {read.error && !isSessionEnded(read.error) && (
        <div className="p-4">
          <ReadError
            message={
              reply && !gone
                ? `${replyStatusStale} ${userMessage(read.error)}`
                : readErrorMessage(read.error)
            }
            error={read.error}
            retrying={read.retrying}
            onRetry={read.retry}
          />
        </div>
      )}
    </section>
  );
}
