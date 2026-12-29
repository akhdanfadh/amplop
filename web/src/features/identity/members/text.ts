import type { Member } from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";

/**
 * MemberAction is a change an administrator can ask of an account, as the
 * API names it in a member's allowedActions.
 */
export type MemberAction = Member["allowedActions"][number];

/**
 * Words is how the page names one action.
 */
type Words = {
  /**
   * The row's button and the dialog's title verb. The row names the member.
   */
  action: string;
  /**
   * The dialog's confirming button.
   */
  confirm: string;
  /**
   * The verb, for a failure: "Couldn't deactivate jo@example.com."
   */
  verb: string;
  /**
   * The confirming button while the change is saved.
   */
  working: string;
  /**
   * Its past participle, for a failure: "whether jo@example.com was
   * deactivated".
   */
  done: string;
  /**
   * What the change means for the member, in the dialog.
   */
  consequence: string;
};

/**
 * Every action the contract lists has its words, so a new one fails the
 * build until the page can offer it.
 */
const words: Record<MemberAction, Words> = {
  deactivate: {
    action: "Deactivate",
    confirm: "Deactivate member",
    verb: "deactivate",
    working: "Deactivating...",
    done: "deactivated",
    consequence:
      "They will be signed out of every browser and won't be able to sign in. Their connected accounts will stop syncing, and messages still waiting to be sent will fail. Their member account, their connected accounts, and the mail already here will be kept, and you can reactivate them later.",
  },
  reactivate: {
    action: "Reactivate",
    confirm: "Reactivate member",
    verb: "reactivate",
    working: "Reactivating...",
    done: "reactivated",
    consequence:
      "They will be able to sign in as before, and their connected accounts will sync again. Messages that failed while they were deactivated stay unsent until they send them again.",
  },
};

// The page's name, in the settings sidebar and as its title, its lead, and
// what it says when its list can't be read again.

export const membersName = "Members";
export const membersLead = "Everyone with a member account on this amplop.";
export const listReadFailed = "Couldn't refresh the member list.";

/**
 * actionWords returns how the page names action.
 */
export function actionWords(action: MemberAction): Words {
  return words[action];
}

/**
 * offeredAction returns the action member's row offers: the one that
 * changes its status, when the server allows it, else none.
 */
export function offeredAction(member: Member): MemberAction | undefined {
  const next: MemberAction = member.deactivatedAt === null ? "deactivate" : "reactivate";
  return member.allowedActions.includes(next) ? next : undefined;
}

/**
 * changeErrorMessage describes a failed action for email. Repeating an
 * action changes nothing the second time, so a lost answer asks only to try
 * again.
 */
export function changeErrorMessage(err: ApiError, action: MemberAction, email: string): string {
  return failureMessage(
    err,
    `${email} might not have been ${words[action].done}. Try again.`,
    `Couldn't ${words[action].verb} ${email}.`,
  );
}
