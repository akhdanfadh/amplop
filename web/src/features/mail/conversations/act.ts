import { useEffect, useRef } from "react";
import { useNavigate, useRouter } from "@tanstack/react-router";
import type { ActionMail } from "./actions";
import type { Conversation } from "./mail-data";
import { requestRowFocus } from "./focus-request";
import { perform, type Performed } from "./perform";
import type { AppHref, Place } from "./places";
import { closesPane, inList, staysInList } from "./rules";

/**
 * ReaderList is the list a conversation was opened from: one place's, or
 * a search's, which keeps a conversation in any of its places, of account
 * alone when given; key names it for its focus requests (listKey), and
 * back is its address.
 */
export type ReaderList = {
  places: readonly Place[];
  account: number | undefined;
  key: string;
  back: AppHref;
};

/**
 * offeredIn returns the list whose actions a conversation of a list of
 * places offers (actionsFor): its one place, e.g. Spam's, or, for a search
 * of several, "all", which follows the conversation's own places.
 */
export function offeredIn(places: readonly Place[]): Place {
  return places.length === 1 ? places[0] : "all";
}

/**
 * useAct returns act, which runs an action on a conversation of list, in
 * mail, from the reading pane or from the conversation's row, and goBack,
 * which takes the reading pane back to list. openId is the conversation
 * the reading pane shows.
 *
 * On the open conversation, from the pane or its row, an action that closes
 * the pane (closesPane) goes back to the list at once; a refusal then says why
 * on the list. One the provider no longer has goes back too, its row gone,
 * while the address is still the one it was run at.
 *
 * The list's keyboard goes on from the row that takes the conversation's place
 * as an action takes it out of list, as the guess shows it, or from its own row
 * as the pane closes and it stays, e.g. after Mark unread, or after Delete in a
 * search that includes Trash, or as it comes back with its star, e.g. to Starred.
 * Focus goes there too, unless a control outside the list has it, e.g. the
 * pane's star.
 */
export function useAct(
  mail: ActionMail | undefined,
  list: ReaderList,
  openId: string | undefined,
): {
  act: (row: Conversation, act: Performed) => void;
  goBack: () => void;
} {
  const navigate = useNavigate();
  const router = useRouter();
  const { places, account, key, back } = list;
  // Back returns to the list the member came from, as the phone's own back
  // does, so it adds no history, when a row of it opened the conversation;
  // one opened another way, e.g. from a link or Settings' Back to mail,
  // goes to its list in its place, rather than back out of mail.
  const goBack = () => {
    if (router.state.location.state.fromList) router.history.back();
    else void navigate({ ...back, replace: true });
  };
  // Read at the press: a list's rows keep the act they were drawn with.
  const opened = useRef(openId);
  useEffect(() => {
    opened.current = openId;
  }, [openId]);

  const act = (row: Conversation, performed: Performed) => {
    if (!mail) return;
    const open = row.id === opened.current;
    const closes = open && closesPane(row, performed, places, account);
    // The address, not the pane's drawn conversation: a row chosen since
    // moves the address at once, while the pane draws this conversation
    // until the next one's page has loaded.
    const at = router.state.location.href;
    void perform({ mail, conversations: [row], act: performed }).then((outcomes) => {
      const gone = outcomes.get(row.id) === "gone";
      if (open && gone && !closes && router.state.location.href === at) goBack();
    });
    const listed = inList(row, places, account);
    const stays = staysInList(row, performed, places, account);
    // Only its star: with any action, Labels… that brings the row in would take
    // focus from More actions. A row another device took out comes back without
    // the list's keyboard.
    const comesBack = performed === "star" && !listed && stays;
    if (closes || (listed && !stays) || comesBack)
      requestRowFocus(key, { id: row.id, dateMs: row.dateMs, stays });
    if (closes) goBack();
  };
  return { act, goBack };
}
