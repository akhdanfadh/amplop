import { onlineManager } from "@tanstack/react-query";
import { TransactionScope } from "@tanstack/db";
import { describe, expect, it, vi } from "vite-plus/test";
import { beforeSignOut, clearAccountData } from "@/api/account-data";
import { getListPlacesQueryKey } from "@/api/generated/amplop";
import { fakeClock, seconds, type Clock } from "@/test/clock";
import { conversation } from "@/test/mail-api";
import { connection, copyThatUpdates, held, lose, problem } from "@/test/server";
import { twoFrames, waitFor } from "@/test/wait";
import { MailEnded, NotSent, runAction, Withdrawn } from "./actions";
import { mailData, refreshNewest } from "./mail-data";
import type { Action } from "./rules";
import {
  inboxList,
  openMail,
  receive,
  recordAsked,
  silent,
  type Answer,
  type OpenMail,
} from "./test/open-mail";

/**
 * inbox opens an Inbox of count conversations, "Subject 1" the oldest and
 * the first of its rows, each with changes.
 */
const inbox = (count: number, changes = {}) =>
  openMail(Array.from({ length: count }, (_, n) => conversation(n + 1, changes)));

/**
 * run runs action on conversation i of opened.
 */
function run(opened: OpenMail, action: Action, i: number, signal?: AbortSignal) {
  return runAction(opened.mail, { action, ids: [opened.row(i).id] }, signal);
}

/**
 * holdAnswers has amplop hold each of the next count actions, not handled yet,
 * until the gate of the same number resolves. asked is what it is asked, as
 * recordAsked says.
 */
function holdAnswers(opened: OpenMail, count: number) {
  const gates = Array.from({ length: count }, held);
  const asked = recordAsked(
    opened.api,
    gates.map((gate) => async (act) => {
      await gate.promise;
      return act();
    }),
  );
  return { asked, gates };
}

/**
 * uncounted is an answer without the unread counts, as when the server failed
 * to count.
 */
const uncounted = () => Response.json({ data: { conversations: [], refused: [], undo: [] } });

/**
 * slowly is the Answer of an amplop that takes ten seconds for it.
 */
const slowly: Answer = (act) => new Promise<void>((done) => setTimeout(done, 10_000)).then(act);

/**
 * asksAsTabCloses closes the tab, as far as the page can tell, and reports
 * whether the browser would ask first.
 */
function asksAsTabCloses(): boolean {
  const event = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(event);
  return event.defaultPrevented;
}

/**
 * idle waits for an idle moment of the browser.
 */
function idle(): Promise<void> {
  return new Promise((done) => {
    requestIdleCallback(() => done(), { timeout: 1_000 });
  });
}

/**
 * staySixMinutes lets six minutes pass, more than the five TanStack DB keeps a
 * collection that nothing reads (its gcTime's default), and returns once it had
 * its turn to drop one, in an idle moment of the browser.
 */
async function staySixMinutes(clock: Clock) {
  // It goes by the browser's own clock, which then moves with the fake one.
  const now = performance.now.bind(performance);
  const start = Date.now();
  vi.spyOn(performance, "now").mockImplementation(() => now() + (Date.now() - start));
  await clock.advance(6 * 60_000);
  await idle();
  await idle();
}

// These tests press actions with runAction, beside the lists and the counts a
// page draws from, and check what those show and what amplop is asked.
describe("changes pressed one after another", () => {
  it("are sent in the order pressed, whatever conversation each names, one at a time", async () => {
    // Given
    const opened = await inbox(3);
    const { asked, gates } = holdAnswers(opened, 1);

    // When
    const all = [run(opened, "archive", 0), run(opened, "star", 1), run(opened, "unstar", 1)];

    // Then
    expect(opened.subjects()).toEqual(["Subject 3", "Subject 2"]);
    await waitFor(() => expect(asked).toHaveLength(1));
    await twoFrames();
    expect(asked).toEqual(["archive Subject 1"]);
    gates[0].resolve();
    await Promise.all(all);
    expect(asked).toEqual(["archive Subject 1", "star Subject 2", "unstar Subject 2"]);
  });

  it.each([422, 500])(
    "are not stopped by a %i before them, which leaves no field of its own on screen",
    async (status) => {
      // Given
      const opened = await inbox(1);
      const second = held();
      recordAsked(opened.api, [
        () => problem(status),
        async (act) => {
          await second.promise;
          return act();
        },
      ]);

      // When
      const archived = run(opened, "archive", 0);
      const starred = run(opened, "star", 0);

      // Then
      await expect(archived).rejects.toMatchObject({ status });
      expect(opened.row(0)).toMatchObject({ inbox: true, starred: true });
      second.resolve();
      await starred;
      expect(opened.row(0)).toMatchObject({ inbox: true, starred: true });
    },
  );

  it("draw only themselves as they join, not those that wait", async () => {
    // Given: no page shows how often it is drawn. With all that wait drawn again
    // at each press, a press would cost more the more of them wait.
    const opened = await inbox(2);
    const { gates } = holdAnswers(opened, 1);
    const first = run(opened, "star", 0);
    const draws = vi.spyOn(TransactionScope.prototype, "createTransaction");

    // When
    const second = run(opened, "archive", 1);

    // Then
    expect(opened.subjects()).toEqual(["Subject 1"]);
    expect(draws).not.toHaveBeenCalled();
    gates[0].resolve();
    await Promise.all([first, second]);
  });

  it("hold back no new mail", async () => {
    // Given
    const opened = await inbox(2);
    const { gates } = holdAnswers(opened, 1);
    const done = run(opened, "star", 0);
    opened.api.conversations.push(conversation(50));

    // When
    await refreshNewest(opened.mail.client);

    // Then
    await expect.poll(opened.subjects).toEqual(["Subject 50", "Subject 2", "Subject 1"]);
    gates[0].resolve();
    await done;
  });

  it("show on a row that a list opened again has read anew, in every frame", async () => {
    // Given: a star answered, then two archived, the second still waiting, and
    // their list closed.
    const opened = await inbox(3);
    await run(opened, "star", 2);
    const { gates } = holdAnswers(opened, 2);
    const first = run(opened, "archive", 0);
    const second = run(opened, "archive", 1);
    await opened.list.cleanup();
    gates[0].resolve();
    await first;

    // When
    const again = inboxList(opened.mail);
    const frames = new Set<string>();
    again.subscribeChanges(() => {});
    let looking = true;
    const look = () => {
      if (again.size > 0) frames.add([...again.values()].map((row) => row.subject).join());
      if (looking) requestAnimationFrame(look);
    };
    look();
    await again.preload();
    await twoFrames();
    await twoFrames();
    looking = false;

    // Then
    expect([...frames]).toEqual(["Subject 3"]);
    gates[1].resolve();
    await second;
  });

  it("are sent though the browser says that there is no connection", async () => {
    // Given
    const opened = await inbox(1);
    onlineManager.setOnline(false);

    // When
    await run(opened, "archive", 0);

    // Then
    expect(opened.api.actions).toHaveLength(1);
  });

  it("each fail at once with no connection", async () => {
    // Given
    const opened = await inbox(2);
    connection().drop();

    // When
    const all = [run(opened, "archive", 0), run(opened, "archive", 1)];

    // Then
    await expect(all[0]).rejects.toMatchObject({ kind: "network" });
    await expect(all[1]).rejects.toMatchObject({ kind: "network" });
    expect(opened.subjects()).toEqual(["Subject 2", "Subject 1"]);
  });

  it("are each refused in turn while amplop updates", async () => {
    // Given
    const clock = fakeClock();
    const opened = await inbox(2);
    copyThatUpdates("updating");
    const all = Promise.allSettled([run(opened, "archive", 0), run(opened, "archive", 1)]);

    // When: past the 2 seconds or so transport waits for amplop (shownAfterMs).
    await seconds(clock, 4);

    // Then
    for (const end of await all) expect(end).toMatchObject({ reason: { status: 503 } });
  });

  it("are never sent once amplop has updated, when it refused them meanwhile", async () => {
    // Given
    const clock = fakeClock();
    const opened = await inbox(2);
    const copy = copyThatUpdates("updating");
    const all = Promise.allSettled([run(opened, "archive", 0), run(opened, "archive", 1)]);
    await seconds(clock, 4);
    await all;

    // When
    copy.state = "ready";
    await seconds(clock, 5);

    // Then
    expect(opened.api.actions).toEqual([]);
  });
});

describe("changes behind one that got no answer", () => {
  it("fail unsent when it ran out of time, after it", async () => {
    // Given
    const clock = fakeClock();
    const opened = await inbox(2);
    const asked = recordAsked(opened.api, [silent]);
    const failed: unknown[] = [];
    const all = [run(opened, "archive", 0), run(opened, "archive", 1), run(opened, "star", 1)];
    const settled = Promise.all(
      all.map((answer) => answer.catch((err: unknown) => failed.push(err))),
    );

    // When
    await seconds(clock, 16);

    // Then
    await settled;
    const ranOut = failed[0];
    expect(ranOut).toMatchObject({ kind: "timeout" });
    expect(failed.slice(1)).toHaveLength(2);
    for (const err of failed.slice(1)) {
      expect(err).toBeInstanceOf(NotSent);
      expect(err).toHaveProperty("cause", ranOut);
    }
    expect(opened.subjects()).toEqual(["Subject 2", "Subject 1"]);
    expect(opened.row(1).starred).toBe(false);
    expect(asked).toEqual(["archive Subject 1"]);
  });

  it("are tried again from the next press on", async () => {
    // Given
    const clock = fakeClock();
    const opened = await inbox(2);
    const asked = recordAsked(opened.api, [silent]);
    const failed = Promise.allSettled([run(opened, "archive", 0), run(opened, "archive", 0)]);
    await seconds(clock, 16);
    await failed;

    // When
    await run(opened, "star", 1);

    // Then
    expect(asked).toEqual(["archive Subject 1", "star Subject 2"]);
  });

  it("are still sent when its connection was cut", async () => {
    // Given
    const opened = await inbox(2);
    const asked = recordAsked(opened.api, [lose]);

    // When
    const first = run(opened, "archive", 0);
    const second = run(opened, "archive", 1);

    // Then
    await expect(first).rejects.toMatchObject({ kind: "network" });
    await second;
    expect(asked).toEqual(["archive Subject 1", "archive Subject 2"]);
    expect(opened.subjects()).toEqual(["Subject 1"]);
  });
});

describe("a change taken back", () => {
  it("goes alone, and not once it is on its way", async () => {
    // Given: a Mark read on its way and an Archive that waits, both of undo's,
    // and a Star after them.
    const opened = await inbox(3, { unread: true });
    const { asked, gates } = holdAnswers(opened, 1);
    const undo = new AbortController();
    const read = run(opened, "read", 1, undo.signal);
    const archived = run(opened, "archive", 0, undo.signal);
    const starred = run(opened, "star", 0);
    expect(opened.unread()).toBe(1);

    // When
    undo.abort();

    // Then
    await expect(archived).rejects.toBeInstanceOf(Withdrawn);
    expect(opened.row(0)).toMatchObject({ inbox: true, starred: true });
    expect(opened.unread()).toBe(2);
    gates[0].resolve();
    await read;
    await starred;
    expect(asked).toEqual(["read Subject 2", "star Subject 1"]);
  });

  it("before it was pressed is never sent", async () => {
    // Given
    const opened = await inbox(1);

    // When
    const archived = run(opened, "archive", 0, AbortSignal.abort());

    // Then
    await expect(archived).rejects.toBeInstanceOf(Withdrawn);
    expect(opened.api.actions).toEqual([]);
  });

  it("goes with the others of its action in one draw, however many they are", async () => {
    // Given: no page shows how often it is drawn. With a draw for each request,
    // Undo of a bulk action of 1,000 blocked the page for 0.8 seconds.
    const opened = await inbox(4);
    const { gates } = holdAnswers(opened, 1);
    const undo = new AbortController();
    const first = run(opened, "star", 0);
    const waiting = [1, 2, 3].map((i) => run(opened, "archive", i, undo.signal));
    const ended = Promise.allSettled(waiting);
    const draws = vi.spyOn(TransactionScope.prototype, "createTransaction");

    // When
    undo.abort();

    // Then
    expect(draws).toHaveBeenCalledTimes(1);
    expect(opened.subjects()).toEqual(["Subject 4", "Subject 3", "Subject 2", "Subject 1"]);
    gates[0].resolve();
    await Promise.all([first, ended]);
  });
});

describe("changes as the member's session ends", () => {
  it("end unsent, but for one on its way, which ends by its own answer", async () => {
    // Given
    const opened = await inbox(2);
    const answer = held();
    const asked = recordAsked(opened.api, [
      async () => {
        await answer.promise;
        return lose();
      },
    ]);
    const first = run(opened, "archive", 0);
    const second = run(opened, "star", 1);
    await expect.poll(() => asked).toHaveLength(1);

    // When
    clearAccountData(opened.mail.client);

    // Then
    await expect(second).rejects.toBeInstanceOf(MailEnded);
    answer.resolve();
    await expect(first).rejects.toMatchObject({ kind: "network" });
    expect(asked).toEqual(["archive Subject 1"]);
  });

  it("leave none of their rows in the page's memory, also with one on its way", async () => {
    // Given: TanStack DB keeps each transaction, its rows too, until it ends.
    const create = vi.spyOn(TransactionScope.prototype, "createTransaction");
    const opened = await inbox(2);
    const { gates } = holdAnswers(opened, 1);
    const ended = Promise.allSettled([run(opened, "archive", 0), run(opened, "star", 1)]);
    const states = () =>
      create.mock.results.map((made) => made.type === "return" && made.value.state);
    expect(states()).toContain("pending");

    // When
    clearAccountData(opened.mail.client);

    // Then
    expect(states()).not.toContain("pending");
    gates[0].resolve();
    await ended;
  });
});

describe("a change of the next member on the page", () => {
  it("shows and is stored in their own mail, with one of the last member's still on its way", async () => {
    // Given
    const opened = await inbox(1);
    const { asked, gates } = holdAnswers(opened, 1);
    const last = Promise.allSettled([run(opened, "archive", 0)]);
    await expect.poll(() => asked).toHaveLength(1);
    clearAccountData(opened.mail.client);
    opened.api.conversations = [conversation(7), conversation(8)];
    const { client } = opened.mail;
    const mail = { client, ...mailData(client) };
    const list = inboxList(mail);
    list.subscribeChanges(() => {});
    await list.preload();
    const { id } = conversation(7);

    // When
    const archived = runAction(mail, { action: "archive", ids: [id] });

    // Then
    expect([...list.values()].map((row) => row.subject)).toEqual(["Subject 8"]);
    await archived;
    expect(mail.conversations.base.get(id)?.inbox).toBe(false);
    gates[0].resolve();
    await last;
  });
});

describe("the unread counts", () => {
  it("never step back between a change and its answer", async () => {
    // Given
    const opened = await inbox(3, { unread: true });
    const counts = [opened.unread()];
    opened.mail.placeCounts.subscribeChanges(() => {
      if (counts.at(-1) !== opened.unread()) counts.push(opened.unread());
    });

    // When
    await run(opened, "read", 0);

    // Then
    await twoFrames();
    expect(counts).toEqual([3, 2]);
  });

  it("never go below none, e.g. one that lags behind its rows", async () => {
    // Given
    const opened = await inbox(1, { unread: true });
    opened.mail.client.setQueryData(getListPlacesQueryKey(), {
      data: { places: [{ accountId: 1, place: "inbox", name: null, parent: null, unread: 0 }] },
    });
    await expect.poll(opened.unread).toBe(0);

    // When
    const done = run(opened, "read", 0);

    // Then
    expect(opened.unread()).toBe(0);
    await done;
  });

  it("stay down when the list whose rows they count is closed", async () => {
    // Given
    const opened = await inbox(3, { unread: true });
    const { gates } = holdAnswers(opened, 2);
    const [first, ...rest] = [0, 1, 2].map((i) => run(opened, "archive", i));
    expect(opened.unread()).toBe(0);

    // When: what amplop sent goes, though the guesses still show rows over it.
    await opened.list.cleanup();
    expect(opened.mail.conversations.base.size).toBe(0);
    gates[0].resolve();
    await first;

    // Then
    expect(opened.unread()).toBe(0);
    gates[1].resolve();
    await Promise.all(rest);
    expect(opened.unread()).toBe(0);
  });

  it("stay right as the first of two changes on a closed list's row fails", async () => {
    // Given
    const opened = await inbox(3, { unread: true });
    const second = held();
    recordAsked(opened.api, [
      () => problem(500),
      async (act) => {
        await second.promise;
        return act();
      },
    ]);
    const read = run(opened, "read", 0);
    const archived = run(opened, "archive", 0);

    // When
    await opened.list.cleanup();
    await expect(read).rejects.toMatchObject({ status: 500 });

    // Then
    expect(opened.unread()).toBe(2);
    second.resolve();
    await archived;
    expect(opened.unread()).toBe(2);
  });

  it("count a closed list's row as amplop last sent it, as a change from before that fails", async () => {
    // Given: a star on its way, then newer mail that makes its row unread, which
    // is archived.
    const opened = await inbox(2);
    const { api, mail } = opened;
    const { id } = opened.row(0);
    const [first, second] = [held(), held()];
    recordAsked(api, [
      async () => {
        await first.promise;
        return problem(500);
      },
      async (act) => {
        await second.promise;
        return act();
      },
    ]);
    const starred = run(opened, "star", 0);
    receive(api, id);
    await refreshNewest(mail.client);
    await expect.poll(() => mail.conversations.base.get(id)?.unread).toBe(true);
    mail.client.setQueryData(getListPlacesQueryKey(), {
      data: { places: [{ accountId: 1, place: "inbox", name: null, parent: null, unread: 1 }] },
    });
    await expect.poll(opened.unread).toBe(1);
    const archived = run(opened, "archive", 0);
    await opened.list.cleanup();

    // When
    first.resolve();
    await expect(starred).rejects.toMatchObject({ status: 500 });

    // Then
    expect(opened.unread()).toBe(0);
    second.resolve();
    await archived;
  });

  it("count two changes on a closed list's row once, however often they are drawn", async () => {
    // Given: two stars, each answer of which has the changes behind it drawn
    // again.
    const opened = await inbox(3, { unread: true });
    const { gates } = holdAnswers(opened, 3);
    const stars = [run(opened, "star", 1), run(opened, "star", 2)];
    const both = [run(opened, "read", 0), run(opened, "archive", 0)];
    await opened.list.cleanup();

    // When
    gates[0].resolve();
    await stars[0];
    const once = opened.unread();
    gates[1].resolve();
    await stars[1];

    // Then
    expect([once, opened.unread()]).toEqual([2, 2]);
    gates[2].resolve();
    await Promise.all(both);
  });

  it("follow an Undo of an answered change whose row is gone", async () => {
    // Given
    const opened = await inbox(2, { unread: true });
    const { gates } = holdAnswers(opened, 2);
    const archived = run(opened, "archive", 0);
    const starred = run(opened, "star", 1);
    gates[0].resolve();
    const { undo } = await archived;
    await opened.list.cleanup();
    expect(opened.unread()).toBe(1);

    // When
    const undone = runAction(opened.mail, { changes: undo });

    // Then
    expect(opened.unread()).toBe(2);
    gates[1].resolve();
    await Promise.all([starred, undone]);
  });

  it("guess nothing for a row gone since the last change was answered", async () => {
    // Given: marked read here and unread again elsewhere, its list closed between.
    const opened = await inbox(2, { unread: true });
    const { undo } = await run(opened, "read", 0);
    await opened.list.cleanup();
    Object.assign(opened.api.conversations[0], { unread: true });
    opened.mail.client.setQueryData(getListPlacesQueryKey(), {
      data: { places: [{ accountId: 1, place: "inbox", name: null, parent: null, unread: 2 }] },
    });
    await expect.poll(opened.unread).toBe(2);

    // When
    const undone = runAction(opened.mail, { changes: undo });

    // Then
    expect(opened.unread()).toBe(2);
    await undone;
  });

  it("read again after an answer without them hold back no later change", async () => {
    // Given
    const opened = await inbox(2, { unread: true });
    const asked = recordAsked(opened.api, [uncounted, uncounted]);
    const counts = held();
    opened.api.server.on("GET", "/api/v0/places", async (_, earlier) => {
      await counts.promise;
      return earlier();
    });

    // When
    const both = [run(opened, "read", 0), run(opened, "read", 1)];

    // Then
    await expect.poll(() => asked).toHaveLength(2);
    counts.resolve();
    await Promise.all(both);
  });
});

describe("changes while no page shows mail", () => {
  it("still show, with their counts, once one does again after some minutes", async () => {
    // Given: an Archive behind forty others, as when a bulk action is on its
    // way, each of which takes amplop ten seconds.
    const clock = fakeClock();
    const opened = await inbox(3, { unread: true });
    recordAsked(
      opened.api,
      Array.from({ length: 41 }, () => slowly),
    );
    const others = Array.from({ length: 40 }, (_, n) => run(opened, n % 2 ? "unstar" : "star", 1));
    const all = Promise.all([...others, run(opened, "archive", 0)]);
    await opened.close();
    await staySixMinutes(clock);
    // One more is answered, which has the rest drawn again.
    await seconds(clock, 10);
    expect(opened.api.actions.length).toBeLessThan(40);

    // When: the counts come after the rows.
    const again = inboxList(opened.mail);
    again.subscribeChanges(() => {});
    await again.preload();
    await twoFrames();
    opened.mail.placeCounts.subscribeChanges(() => {});
    await opened.mail.placeCounts.preload();
    await twoFrames();

    // Then
    expect([...again.values()].map((row) => row.subject)).toEqual(["Subject 3", "Subject 2"]);
    expect(opened.unread()).toBe(2);
    await seconds(clock, 60);
    await all;
  });

  it("keep no mail loaded once they are answered", async () => {
    // Given
    const clock = fakeClock();
    const opened = await inbox(2);
    await run(opened, "archive", 0);
    await opened.close();
    await staySixMinutes(clock);
    const before = opened.api.requests.length;

    // When: whatever is loaded still is read again.
    await opened.mail.client.invalidateQueries();

    // Then
    expect(opened.api.requests.slice(before)).toEqual([]);
  });
});

describe("leaving while changes wait", () => {
  it("has the browser ask as the tab closes while one is not sent", async () => {
    // Given
    const opened = await inbox(2);
    const { gates } = holdAnswers(opened, 1);
    const all = [run(opened, "archive", 0), run(opened, "star", 1)];

    // When
    const asks = asksAsTabCloses();

    // Then
    expect(asks).toBe(true);
    gates[0].resolve();
    await Promise.all(all);
  });

  it("closes the tab without a question once the last one is on its way", async () => {
    // Given
    const opened = await inbox(2);
    const { asked, gates } = holdAnswers(opened, 2);
    const all = [run(opened, "archive", 0), run(opened, "star", 1)];
    gates[0].resolve();
    await expect.poll(() => asked).toHaveLength(2);

    // When
    const asks = asksAsTabCloses();

    // Then
    expect(asks).toBe(false);
    gates[1].resolve();
    await Promise.all(all);
  });

  it("leaves the browser no listener for the tab's close once none is left", async () => {
    // Given: a page should have one only while something would be lost
    // (https://developer.mozilla.org/en-US/docs/Web/API/Window/beforeunload_event#usage_notes).
    const opened = await inbox(1);
    const added = vi.spyOn(window, "addEventListener");
    const removed = vi.spyOn(window, "removeEventListener");
    const listeners = () => {
      const gone = new Set(removed.mock.calls.map(([, listener]) => listener));
      return added.mock.calls.filter(
        ([type, listener]) => type === "beforeunload" && !gone.has(listener),
      );
    };
    const { gates } = holdAnswers(opened, 1);
    const only = run(opened, "archive", 0);
    expect(listeners()).toHaveLength(1);

    // When
    gates[0].resolve();
    await only;

    // Then
    await expect.poll(listeners).toHaveLength(0);
  });

  it("has a Sign out wait until the last one is on its way", async () => {
    // Given
    const opened = await inbox(2);
    const { asked, gates } = holdAnswers(opened, 2);
    const all = [run(opened, "archive", 0), run(opened, "star", 1)];
    let left = false;

    // When
    const leaving = beforeSignOut(opened.mail.client).then(() => (left = true));

    // Then
    await twoFrames();
    expect(left).toBe(false);
    gates[0].resolve();
    await leaving;
    expect(asked).toEqual(["archive Subject 1", "star Subject 2"]);
    gates[1].resolve();
    await Promise.all(all);
  });

  it("has a Sign out wait for none pressed after it", async () => {
    // Given
    const opened = await inbox(3);
    const { asked, gates } = holdAnswers(opened, 3);
    const all = [run(opened, "star", 0), run(opened, "star", 1)];
    let left = false;
    const leaving = beforeSignOut(opened.mail.client).then(() => (left = true));
    all.push(run(opened, "star", 2));

    // When: the last one pressed before it goes out.
    gates[0].resolve();
    await expect.poll(() => asked).toHaveLength(2);
    await twoFrames();

    // Then
    expect(left).toBe(true);
    for (const gate of gates) gate.resolve();
    await Promise.all([...all, leaving]);
  });

  it("has a Sign out wait for none when the only one is on its way", async () => {
    // Given
    const opened = await inbox(1);
    const { gates } = holdAnswers(opened, 1);
    const only = run(opened, "archive", 0);

    // When
    await beforeSignOut(opened.mail.client);

    // Then
    expect(opened.api.actions).toEqual([]);
    gates[0].resolve();
    await only;
  });
});
