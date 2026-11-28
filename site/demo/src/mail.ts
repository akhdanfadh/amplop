import { http } from "msw";
import type {
  ConversationChange,
  ConversationRow,
  RefusedConversation,
  ResponseConversationActionResult,
  ResponseConversationDetail,
  ResponseConversationPage,
  ResponseNewConversationCount,
  ResponsePlaces,
} from "@/api/generated/model";
import { ApplyConversationActionBody } from "@/api/generated/model/applyConversationActionBody.zod";
import { ChangeConversationsBody } from "@/api/generated/model/changeConversationsBody.zod";
import { listConversationsParamsLimitDefault } from "@/api/generated/model/listConversationsParams.zod";
import { settle } from "./outgoing";
import {
  accountNotFound,
  api,
  invalid,
  json,
  labelNotFound,
  notFound,
  readBody,
} from "./respond";
import {
  accountOf,
  act,
  byNewest,
  change,
  conversations,
  excerpt,
  inPlace,
  isView,
  labelOrder,
  labels,
  places,
  reachOfAction,
  reachOfChange,
  row,
  shown,
  stateOf,
  undoOf,
  type Conversation,
  type Reach,
} from "./store";

// The Conversations operations: the places and their lists, one
// conversation, and the actions and changes, kept in store.ts.

// listed returns the rows of place, of one account or all, newest first;
// or a 404 for a place or account the member has not.
function listed(url: URL): ConversationRow[] | Response {
  const place = url.searchParams.get("place") ?? "";
  const accountParam = url.searchParams.get("account");
  const account = accountParam === null ? undefined : Number(accountParam);
  if (account !== undefined && !accountOf(account)) return accountNotFound();
  if (!isView(place) && !labels.has(place)) return labelNotFound();
  return (
    [...conversations.values()]
      .filter((c) => (account === undefined || c.accountId === account) && inPlace(c, place))
      .map(row)
      // oxlint-disable-next-line unicorn/no-array-sort -- a new array; tsconfig's lib has no toSorted.
      .sort(byNewest)
  );
}

// actionResult returns what an action or a change answers: the changed
// rows in the order of ids, the places' counts, the ids refused, and the
// changes that undo it, one per kind of change, each within what reach
// says the action or change may change of that conversation.
function actionResult(
  ids: string[],
  apply: (conversation: Conversation) => void,
  reach: (id: string) => Reach,
): ResponseConversationActionResult {
  const changed: ConversationRow[] = [];
  const refused: RefusedConversation[] = [];
  const undo = new Map<string, ConversationChange>();
  for (const id of ids) {
    const conversation = conversations.get(id);
    if (!conversation) {
      refused.push({ id, reason: "not-found" });
      continue;
    }
    const before = stateOf(conversation);
    apply(conversation);
    const after = stateOf(conversation);
    changed.push(after.row);
    const back = undoOf(before, after, reach(id));
    if (!back) continue;
    const key = JSON.stringify(back);
    const same = undo.get(key);
    if (same) same.ids.push(id);
    else undo.set(key, { ids: [id], ...back });
  }
  return { data: { conversations: changed, places: places(), refused, undo: [...undo.values()] } };
}

export const mailHandlers = [
  http.get(`${api}/places`, () => {
    settle();
    return json<ResponsePlaces>({ data: { places: places() } });
  }),

  http.get(`${api}/conversations`, ({ request }) => {
    settle();
    const url = new URL(request.url);
    const rows = listed(url);
    if (rows instanceof Response) return rows;
    const limit = Number(url.searchParams.get("limit") ?? listConversationsParamsLimitDefault);
    const before = url.searchParams.get("before");
    const beforeId = url.searchParams.get("beforeId");
    // Older than before, or of its date with a lower id than beforeId.
    const page = rows.filter((r) => {
      if (before === null) return true;
      const date = Date.parse(r.date);
      const at = Date.parse(before);
      return date < at || (beforeId !== null && date === at && r.id < beforeId);
    });
    return json<ResponseConversationPage>({ data: { conversations: page.slice(0, limit) } });
  }),

  http.get(`${api}/conversations/new-count`, ({ request }) => {
    settle();
    const url = new URL(request.url);
    const rows = listed(url);
    if (rows instanceof Response) return rows;
    const after = Date.parse(url.searchParams.get("after") ?? "");
    const count = rows.filter((r) => Date.parse(r.date) > after).length;
    return json<ResponseNewConversationCount>({ data: { count } });
  }),

  http.post(`${api}/conversations/actions`, async ({ request }) => {
    const body = await readBody(request, ApplyConversationActionBody);
    if (!body) return invalid();
    return json<ResponseConversationActionResult>(
      actionResult(
        body.ids,
        (conversation) => act(conversation, body.action),
        () => reachOfAction(body.action),
      ),
    );
  }),

  http.post(`${api}/conversations/changes`, async ({ request }) => {
    const body = await readBody(request, ChangeConversationsBody);
    if (!body) return invalid();
    // A label must be one of the conversation's own account.
    for (const c of body.changes) {
      for (const place of [...(c.add ?? []), ...(c.remove ?? [])]) {
        if (isView(place)) continue;
        const label = labels.get(place);
        for (const id of c.ids) {
          const conversation = conversations.get(id);
          if (conversation && label?.accountId !== conversation.accountId) return labelNotFound();
        }
      }
    }
    const byId = new Map(body.changes.flatMap((c) => c.ids.map((id) => [id, c] as const)));
    return json<ResponseConversationActionResult>(
      actionResult(
        [...byId.keys()],
        (conversation) => change(conversation, byId.get(conversation.id)!),
        (id) => reachOfChange(byId.get(id)!),
      ),
    );
  }),

  http.get(`${api}/conversations/:id`, ({ params }) => {
    settle();
    const conversation = conversations.get(String(params.id));
    if (!conversation) {
      return notFound(
        "/api/v0/problems/conversation-not-found",
        "Conversation not found",
        "The conversation does not exist. It may have been deleted.",
      );
    }
    return json<ResponseConversationDetail>({
      data: {
        conversation: row(conversation),
        messages: shown(conversation).map((m) => ({
          answers: m.answers,
          attachments: m.parts.some((p) => !p.cid),
          cc: m.cc,
          date: new Date(m.date).toISOString(),
          from: m.from,
          id: m.id,
          // Its own labels, in Spam or Trash too.
          labelIds: labelOrder(m.labels),
          preview: excerpt(m),
          replyTo: [],
          sent: m.sent,
          spam: m.spam,
          starred: m.starred,
          subject: m.subject,
          to: m.to,
          trash: m.trash,
          unread: m.unread,
        })),
        providerUrl: null,
      },
    });
  }),
];
