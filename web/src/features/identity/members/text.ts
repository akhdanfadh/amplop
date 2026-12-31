import type { Member } from "@/api/generated/model";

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
   * Its past participle, for a failure: "jo@example.com might not have been
   * deactivated."
   */
  done: string;
  /**
   * What the change means for the member, in the dialog.
   */
  consequence: string;
};

/**
 * How the page names each action. Every action the contract lists has its
 * words, so a new one fails the build until the page can offer it.
 */
export const actionWords: Record<MemberAction, Words> = {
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

/**
 * What an action means during maintenance, where it differs.
 */
const maintenanceConsequences: Partial<Record<MemberAction, string>> = {
  reactivate:
    "Their connected accounts will sync again now, and they will be able to sign in as before once maintenance ends. Messages that failed while they were deactivated stay unsent until they send them again.",
};

/**
 * actionConsequence says what action means for the member, underMaintenance
 * saying whether amplop is under maintenance.
 */
export function actionConsequence(action: MemberAction, underMaintenance: boolean): string {
  return (
    (underMaintenance ? maintenanceConsequences[action] : undefined) ??
    actionWords[action].consequence
  );
}

/**
 * The page's name, in the settings sidebar and as its title.
 */
export const membersName = "Members";
