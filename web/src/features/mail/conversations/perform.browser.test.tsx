import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { clearAccountData } from "@/api/account-data";
import { Toaster } from "@/components/ui/toast";
import { fakeClock, seconds } from "@/test/clock";
import { conversation, listedAccount, mailApi, type MailApi } from "@/test/mail-api";
import { testQueryClient } from "@/test/query-client";
import { held, problem } from "@/test/server";
import { twoFrames } from "@/test/wait";
import type { ActionMail } from "./actions";
import { mailData, toConversation } from "./mail-data";
import { perform } from "./perform";
import {
  inboxList,
  openMail,
  recordAsked,
  silent,
  undoButton,
  type Answer,
  type OpenMail,
} from "./test/open-mail";
import { labelWords, moveWords } from "./words";

// Labels' ids, as List Places gives them.

const work = "00000000-0000-4000-8000-0000000000a1";
const travel = "00000000-0000-4000-8000-0000000000a2";

/**
 * openInbox serves api and returns the mail of a client with an open Inbox
 * list, as a mail page has it, beside the app's toasts.
 */
async function openInbox(api: MailApi): Promise<ActionMail> {
  api.server.install();
  const client = testQueryClient();
  const { conversations, placeCounts } = mailData(client);
  const mail = { client, conversations, placeCounts };
  const list = inboxList(mail);
  list.subscribeChanges(() => {});
  placeCounts.subscribeChanges(() => {});
  await Promise.all([list.preload(), placeCounts.preload()]);
  await render(<Toaster />);
  return mail;
}

/**
 * holdNext keeps the next request to path from api's server until release
 * lets it go, then gives outcome: the answer, or a failure; reached reports
 * whether that request is held.
 */
function holdNext(
  api: MailApi,
  path: "/api/v0/conversations/actions" | "/api/v0/conversations/changes",
  outcome: "answer" | "fail",
): { release: () => void; reached: () => boolean } {
  const gate = held();
  let reached = false;
  api.server.once("POST", path, async (_asked, earlier) => {
    reached = true;
    await gate.promise;
    if (outcome === "fail") api.failAction = 500;
    return earlier();
  });
  return { release: gate.resolve, reached: () => reached };
}

/**
 * moveTo returns the move of the conversation id from the Inbox to Work,
 * as Move to sends it.
 */
function moveTo(id: string) {
  return {
    changes: [{ ids: [id], add: [work], remove: ["inbox" as const] }],
    words: moveWords("Work"),
  };
}

/**
 * archiveBothThenDeleteFirst archives opened's two conversations, in a request
 * that waits until fail has it fail, and deletes "Subject 1", behind it. ended
 * settles once both have.
 */
function archiveBothThenDeleteFirst(opened: OpenMail) {
  const { mail } = opened;
  const { release } = holdNext(opened.api, "/api/v0/conversations/actions", "fail");
  const both = [opened.row(0), opened.row(1)];
  const ended = Promise.all([
    perform({ mail, conversations: both, act: "archive" }),
    perform({ mail, conversations: [both[0]], act: "trash" }),
  ]);
  return { fail: release, ended };
}

/**
 * refuse is the Answer of an amplop at fault.
 */
const refuse: Answer = () => problem(500);

/**
 * noAnswer is the reason of each failure shown that got no answer in time.
 */
const noAnswer = () => page.getByText(/This might not have worked/);

describe("perform", () => {
  it("says nothing of a slow Archive's failure once a later Move to moved the conversation", async () => {
    const row = conversation(1);
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const { release } = holdNext(api, "/api/v0/conversations/actions", "fail");
    const shown = toConversation(row);

    const archived = perform({ mail, conversations: [shown], act: "archive" });
    const moved = perform({ mail, conversations: [shown], act: moveTo(row.id) });
    release();

    expect((await archived).get(row.id)).toBe("failed");
    expect((await moved).get(row.id)).toBe("applied");
    expect(page.getByText("Couldn't archive the conversation").query()).toBeNull();
  });

  it("still says a slow Archive's failure after a later label left the Inbox as it was", async () => {
    const row = conversation(1);
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const { release } = holdNext(api, "/api/v0/conversations/actions", "fail");
    const shown = toConversation(row);

    const archived = perform({ mail, conversations: [shown], act: "archive" });
    const labelled = perform({
      mail,
      conversations: [shown],
      act: { changes: [{ ids: [row.id], add: [work] }], words: labelWords(["Work"], []) },
    });
    release();

    expect((await archived).get(row.id)).toBe("failed");
    expect((await labelled).get(row.id)).toBe("applied");
    await expect.element(page.getByText("Couldn't archive the conversation")).toBeVisible();
  });

  it("says nothing of a slow Move to's failure once a later Delete moved the conversation", async () => {
    const row = conversation(1);
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const { release } = holdNext(api, "/api/v0/conversations/changes", "fail");
    // Delete's answer waits too, so the Move to's failure lands alone.
    const { release: answerDelete } = holdNext(api, "/api/v0/conversations/actions", "answer");
    const shown = toConversation(row);

    const moved = perform({ mail, conversations: [shown], act: moveTo(row.id) });
    const deleted = perform({ mail, conversations: [shown], act: "trash" });
    release();

    expect((await moved).get(row.id)).toBe("failed");
    expect(page.getByText("Couldn't move the conversation to Work").query()).toBeNull();
    answerDelete();
    expect((await deleted).get(row.id)).toBe("applied");
  });

  it("says nothing of an Undo's failure once a later Delete moved the conversation", async () => {
    // Given: an Undo on its way, and the Delete behind it.
    const opened = await openMail([conversation(1)]);
    const shown = opened.row(0);
    await perform({ mail: opened.mail, conversations: [shown], act: "archive" });
    const { release, reached } = holdNext(opened.api, "/api/v0/conversations/changes", "fail");
    await userEvent.click(undoButton());
    await expect.poll(reached).toBe(true);
    const deleted = perform({ mail: opened.mail, conversations: [shown], act: "trash" });

    // When
    release();

    // Then
    expect((await deleted).get(shown.id)).toBe("applied");
    await twoFrames();
    expect(page.getByText("Couldn't undo").query()).toBeNull();
  });

  it("does not say that a star is undone when its Undo failed, though a later star works", async () => {
    // Given: an Undo on its way, and behind it a star that shows no Undo bar,
    // which would hide what is said.
    const opened = await openMail([conversation(1)]);
    const shown = { mail: opened.mail, conversations: [opened.row(0)] };
    await perform({ ...shown, act: "star", from: "picked" });
    const { release, reached } = holdNext(opened.api, "/api/v0/conversations/changes", "fail");
    await userEvent.click(undoButton());
    await expect.poll(reached).toBe(true);
    const starred = perform({ ...shown, act: "star" });

    // When
    release();

    // Then
    expect([...(await starred).values()]).toEqual(["applied"]);
    await twoFrames();
    expect(page.getByText(/^(Couldn't undo|Undone)/).query()).toBeNull();
  });

  it("closes a failure once what no later action changed again works too", async () => {
    // Given: Work and Travel not taken off, and Work then taken off by a later
    // action, which waited behind the first.
    const opened = await openMail([conversation(1, { labelIds: [work, travel] })]);
    const shown = opened.row(0);
    const remove = (labels: string[], names: string[]) =>
      perform({
        mail: opened.mail,
        conversations: [shown],
        act: { changes: [{ ids: [shown.id], remove: labels }], words: labelWords([], names) },
      });
    const { release } = holdNext(opened.api, "/api/v0/conversations/changes", "fail");
    const both = remove([work, travel], ["Work", "Travel"]);
    const again = remove([work], ["Work"]);
    release();
    await Promise.all([both, again]);
    const error = page.getByText("Couldn't change labels on the conversation");
    await expect.element(error).toBeVisible();

    // When
    await remove([travel], ["Travel"]);

    // Then
    await expect.element(error).not.toBeInTheDocument();
  });

  it("closes a failed Archive's message once Delete of the conversation works", async () => {
    // Given
    const opened = await openMail([conversation(1)]);
    const shown = { mail: opened.mail, conversations: [opened.row(0)] };
    opened.api.failAction = 500;
    await perform({ ...shown, act: "archive" });
    const error = page.getByText("Couldn't archive the conversation");
    await expect.element(error).toBeVisible();

    // When
    await perform({ ...shown, act: "trash" });

    // Then
    await expect.element(error).not.toBeInTheDocument();
  });

  it("closes a failure to remove a star once Undo of that star works", async () => {
    // Given
    const opened = await openMail([conversation(1)]);
    const star = { mail: opened.mail, conversations: [opened.row(0)] };
    await perform({ ...star, act: "star", from: "picked" });
    opened.api.failAction = 500;
    await perform({ ...star, act: "unstar" });
    const error = page.getByText("Couldn't remove the star");
    await expect.element(error).toBeVisible();

    // When
    await userEvent.click(undoButton());

    // Then
    await expect.element(error).not.toBeInTheDocument();
    expect(opened.row(0).starred).toBe(false);
  });

  it("closes a failed star's message once the star works, though the unstar behind it fails", async () => {
    // Given
    const opened = await openMail([conversation(1)]);
    const shown = { mail: opened.mail, conversations: [opened.row(0)] };
    recordAsked(opened.api, [refuse, (act) => act(), refuse]);
    await perform({ ...shown, act: "star" });
    const error = page.getByText("Couldn't star the conversation");
    await expect.element(error).toBeVisible();

    // When
    await Promise.all([perform({ ...shown, act: "star" }), perform({ ...shown, act: "unstar" })]);

    // Then
    await expect.element(page.getByText("Couldn't remove the star")).toBeVisible();
    await expect.element(error).not.toBeInTheDocument();
    expect(opened.row(0).starred).toBe(true);
  });

  it("closes a failed Mark read's message once it works, though a Mark unread behind it was taken back", async () => {
    // Given
    const opened = await openMail([conversation(1, { unread: true })]);
    const shown = { mail: opened.mail, conversations: [opened.row(0)] };
    const gate = held();
    recordAsked(opened.api, [
      refuse,
      async (act) => {
        await gate.promise;
        return act();
      },
    ]);
    await perform({ ...shown, act: "read" });
    const error = page.getByText(/^Couldn't mark/);
    await expect.element(error).toBeVisible();
    const again = perform({ ...shown, act: "read" });
    const unread = perform({ ...shown, act: "unread", from: "picked" });
    await userEvent.click(undoButton());
    expect([...(await unread).values()]).toEqual(["withdrawn"]);

    // When
    gate.resolve();
    await again;

    // Then
    await expect.element(error).not.toBeInTheDocument();
    expect(opened.row(0).unread).toBe(false);
  });

  it("closes a failure to remove a star once Undo of that star works, though a star behind it fails", async () => {
    // Given
    const opened = await openMail([conversation(1)]);
    const shown = { mail: opened.mail, conversations: [opened.row(0)] };
    await perform({ ...shown, act: "star", from: "picked" });
    const gate = held();
    const asked = recordAsked(opened.api, [
      refuse,
      async (act) => {
        await gate.promise;
        return act();
      },
      refuse,
    ]);
    await perform({ ...shown, act: "unstar" });
    const error = page.getByText("Couldn't remove the star");
    await expect.element(error).toBeVisible();
    await userEvent.click(undoButton());
    await expect.poll(() => asked).toHaveLength(2);
    const star = perform({ ...shown, act: "star" });

    // When
    gate.resolve();
    await star;

    // Then
    await expect.element(page.getByText("Couldn't star the conversation")).toBeVisible();
    await expect.element(error).not.toBeInTheDocument();
    expect(opened.row(0).starred).toBe(false);
  });

  it("takes back what waits at its Undo, says it is undone, and shows no failure", async () => {
    // Given
    const opened = await openMail([conversation(1), conversation(2)]);
    const gate = held();
    const asked = recordAsked(opened.api, [
      async (act) => {
        await gate.promise;
        return act();
      },
    ]);
    const star = perform({ mail: opened.mail, conversations: [opened.row(1)], act: "star" });
    const archive = perform({ mail: opened.mail, conversations: [opened.row(0)], act: "archive" });
    expect(opened.subjects()).toEqual(["Subject 2"]);

    // When
    await userEvent.click(undoButton());

    // Then
    expect([...(await archive).values()]).toEqual(["withdrawn"]);
    expect(opened.subjects()).toEqual(["Subject 2", "Subject 1"]);
    await expect.element(page.getByText("Undone: Subject 1.")).toBeInTheDocument();
    gate.resolve();
    await star;
    await twoFrames();
    expect(asked).toEqual(["star Subject 2"]);
    expect(page.getByText(/^Couldn't/).query()).toBeNull();
  });

  it("says only the failure of an action on its way at its Undo, which then fails", async () => {
    // Given
    const opened = await openMail([conversation(1)]);
    const gate = held();
    const asked = recordAsked(opened.api, [
      async () => {
        await gate.promise;
        return problem(500);
      },
    ]);
    const archive = perform({ mail: opened.mail, conversations: [opened.row(0)], act: "archive" });
    await userEvent.click(undoButton());

    // When
    gate.resolve();

    // Then
    expect([...(await archive).values()]).toEqual(["failed"]);
    await expect.element(page.getByText("Couldn't archive the conversation")).toBeVisible();
    await twoFrames();
    expect(page.getByText(/^Undone/).query()).toBeNull();
    expect(opened.subjects()).toEqual(["Subject 1"]);
    expect(asked).toEqual(["archive Subject 1"]);
  });

  it("says of an Undo only what it took back, when the request on its way then fails", async () => {
    // Given: 26 archived, in two requests (conversationActionBodyIdsMax).
    const opened = await openMail(Array.from({ length: 26 }, (_, n) => conversation(n + 1)));
    const gate = held();
    const asked = recordAsked(opened.api, [
      async () => {
        await gate.promise;
        return problem(500);
      },
    ]);
    const conversations = [...opened.list.values()];
    const archive = perform({ mail: opened.mail, conversations, act: "archive" });
    await expect.poll(() => asked).toHaveLength(1);
    await userEvent.click(undoButton());

    // When
    gate.resolve();
    await archive;

    // Then
    await expect.element(page.getByText("Couldn't archive 25 conversations")).toBeVisible();
    await expect.element(page.getByText("Undone: Subject 1.")).toBeInTheDocument();
  });

  it("counts in a failure only what no later action changed again", async () => {
    // Given
    const opened = await openMail([conversation(1), conversation(2)]);
    const { fail, ended } = archiveBothThenDeleteFirst(opened);

    // When
    fail();
    await ended;

    // Then
    await expect.element(page.getByText("Couldn't archive 1 conversation")).toBeVisible();
  });

  it("names under a failure's Details only what no later action changed again", async () => {
    // Given
    const opened = await openMail([conversation(1), conversation(2)]);
    const { fail, ended } = archiveBothThenDeleteFirst(opened);
    fail();
    await ended;

    // When
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    // Then
    const names = page.getByRole("list", { name: "Not sent" });
    await expect.element(names).toHaveTextContent("Subject 2");
  });

  it("says each that comes back unsent behind one with no answer in time, with the reason", async () => {
    // Given
    const clock = fakeClock();
    const opened = await openMail([conversation(1), conversation(2)]);
    recordAsked(opened.api, [silent]);
    const archive = perform({ mail: opened.mail, conversations: [opened.row(0)], act: "archive" });
    const trash = perform({ mail: opened.mail, conversations: [opened.row(1)], act: "trash" });

    // When
    await seconds(clock, 16);

    // Then
    expect([...(await archive).values(), ...(await trash).values()]).toEqual(["failed", "failed"]);
    await expect.element(page.getByText("Couldn't archive the conversation")).toBeVisible();
    await expect.element(page.getByText("Couldn't delete the conversation")).toBeVisible();
    expect(noAnswer().elements()).toHaveLength(2);
    expect(opened.subjects()).toEqual(["Subject 2", "Subject 1"]);
  });

  it("says once that two archives failed, the second unsent behind the first", async () => {
    // Given
    const clock = fakeClock();
    const opened = await openMail([conversation(1), conversation(2)]);
    recordAsked(opened.api, [silent]);
    const archives = [0, 1].map((i) =>
      perform({ mail: opened.mail, conversations: [opened.row(i)], act: "archive" }),
    );

    // When
    await seconds(clock, 16);

    // Then
    await Promise.all(archives);
    await expect.element(page.getByText("Couldn't archive the conversation")).toBeVisible();
    await twoFrames();
    expect(page.getByText("Couldn't archive the conversation").elements()).toHaveLength(1);
    expect(noAnswer().elements()).toHaveLength(1);
  });

  it("says why an Undo failed that comes back unsent behind one with no answer in time", async () => {
    // Given
    const clock = fakeClock();
    const opened = await openMail([conversation(1), conversation(2)]);
    await perform({ mail: opened.mail, conversations: [opened.row(0)], act: "archive" });
    recordAsked(opened.api, [silent]);
    const star = perform({ mail: opened.mail, conversations: [opened.row(1)], act: "star" });
    await userEvent.click(undoButton());

    // When
    await seconds(clock, 16);

    // Then
    await star;
    await expect.element(page.getByText("Couldn't undo")).toBeVisible();
    expect(noAnswer().elements()).toHaveLength(2);
  });

  it("says nothing on the page the next member sees of an Undo that waited as the session ended", async () => {
    // Given: 26 archived, in a request on its way and one that Undo took back
    // (conversationActionBodyIdsMax).
    const opened = await openMail(Array.from({ length: 26 }, (_, n) => conversation(n + 1)));
    const gate = held();
    const asked = recordAsked(opened.api, [
      async () => {
        await gate.promise;
        return problem(500);
      },
    ]);
    const conversations = [...opened.list.values()];
    const archive = perform({ mail: opened.mail, conversations, act: "archive" });
    await expect.poll(() => asked).toHaveLength(1);
    await userEvent.click(undoButton());
    clearAccountData(opened.mail.client);

    // When
    gate.resolve();
    await archive;

    // Then
    await twoFrames();
    expect(page.getByText(/^(Undone|Couldn't)/).query()).toBeNull();
  });
});
