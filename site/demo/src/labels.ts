import { http } from "msw";
import type { ResponseDeletedLabels, ResponseLabelResource } from "@/api/generated/model";
import { LabelCreateInputBody } from "@/api/generated/model/labelCreateInputBody.zod";
import { LabelEditInputBody } from "@/api/generated/model/labelEditInputBody.zod";
import { accountNotFound, api, invalid, json, labelNotFound, readBody } from "./respond";
import { accountOf, conversations, fullName, labels, type Label } from "./store";

// The Labels operations: make, rename, nest, and delete an account's
// labels, which Gmail would keep, with Gmail's own refusals.

// Gmail keeps these names for its own labels.
const reserved = new Set([
  "inbox",
  "sent",
  "drafts",
  "spam",
  "trash",
  "starred",
  "important",
  "chat",
  "unread",
  "all mail",
  "scheduled",
  "snoozed",
]);

// Gmail's limit on a label's full name, with the names it is under.
const longestName = 225;

const nameError = (message: string) => invalid([{ location: "body.name", message }]);
const parentError = () =>
  invalid([
    {
      location: "body.parent",
      message: "Choose one of this account's labels, not this one or one inside it.",
    },
  ]);

// inside reports whether label is under, or is, ancestor.
function inside(label: Label, ancestor: string): boolean {
  if (label.id === ancestor) return true;
  const parent = label.parent ? labels.get(label.parent) : undefined;
  return parent ? inside(parent, ancestor) : false;
}

// refusal returns the 422 Gmail would answer for a label of accountId
// named name under parent, or undefined when it takes it. name is as
// Gmail saves it. self is the label being edited, if any: a name it
// already has may hold the separator, as Gmail named it.
function refusal(
  accountId: number,
  name: string,
  parent: string | null,
  self?: Label,
): Response | undefined {
  if (name.includes("/") && name !== self?.name) return nameError('Can\'t contain "/".');
  if (parent !== null) {
    const above = labels.get(parent);
    if (!above || above.accountId !== accountId) return parentError();
    if (self && inside(above, self.id)) return parentError();
  }
  if (parent === null && reserved.has(name.toLowerCase())) {
    return nameError("Gmail keeps this name for its own labels.");
  }
  const full = (parent ? `${fullName(labels.get(parent)!)}/` : "") + name;
  if (full.length > longestName)
    return nameError("Too long with the names of the labels it's under.");
  const taken = [...labels.values()].some(
    (l) =>
      l.accountId === accountId &&
      l.id !== self?.id &&
      fullName(l).toLowerCase() === full.toLowerCase(),
  );
  if (taken) return nameError("This account already has a label with this name.");
  return undefined;
}

// Gmail collapses white space in a name.
const saved = (name: string) => name.trim().replace(/\s+/g, " ");

export const labelHandlers = [
  http.post(`${api}/labels`, async ({ request }) => {
    const body = await readBody(request, LabelCreateInputBody);
    if (!body) return invalid();
    if (!accountOf(body.accountId)) {
      return accountNotFound();
    }
    const name = saved(body.name);
    const refused = refusal(body.accountId, name, body.parent);
    if (refused) return refused;
    const label: Label = {
      id: crypto.randomUUID(),
      accountId: body.accountId,
      name,
      parent: body.parent,
    };
    labels.set(label.id, label);
    return json<ResponseLabelResource>({ data: label }, 201);
  }),

  http.patch(`${api}/labels/:id`, async ({ request, params }) => {
    const label = labels.get(String(params.id));
    if (!label) return labelNotFound();
    const body = await readBody(request, LabelEditInputBody);
    if (!body) return invalid();
    const name = saved(body.name);
    const refused = refusal(label.accountId, name, body.parent, label);
    if (refused) return refused;
    Object.assign(label, { name, parent: body.parent });
    return json<ResponseLabelResource>({ data: label });
  }),

  http.delete(`${api}/labels/:id`, ({ params }) => {
    const label = labels.get(String(params.id));
    if (!label) return labelNotFound();
    // The label and every label inside it; their mail stays.
    const deleted = [...labels.values()].filter((l) => inside(l, label.id)).map((l) => l.id);
    for (const id of deleted) labels.delete(id);
    for (const conversation of conversations.values()) {
      for (const message of conversation.messages) {
        for (const id of deleted) message.labels.delete(id);
      }
    }
    return json<ResponseDeletedLabels>({ data: { deleted } });
  }),
];
