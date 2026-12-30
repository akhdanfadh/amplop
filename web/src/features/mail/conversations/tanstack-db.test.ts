import {
  BasicIndex,
  createCollection,
  eq,
  parseWhereExpression,
  type LoadSubsetOptions,
} from "@tanstack/db";
import { queryCollectionOptions } from "@tanstack/query-db-collection";
import { createLiveQueryCollection } from "@tanstack/react-db";
import { QueryClient } from "@tanstack/react-query";
import { expect, it } from "vite-plus/test";
import { fakeClock, type Clock } from "@/test/clock";

// These tests hold amplop's patches of @tanstack/db and
// @tanstack/query-db-collection (web/patches/), whose reasons are in
// web/pnpm-workspace.yaml. They run the two packages alone, in orders of events
// that the lists' own tests miss.

type Row = { id: number; date: number; open: boolean };

/**
 * How long the server takes to answer a read.
 */
const readMs = 20;

/**
 * How long the server takes to make a change.
 */
const changeMs = 30;

/**
 * later returns once ms have passed on the test's clock.
 */
function later(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * pass moves clock on by ms, one at a time: the packages also wait on timers of
 * no delay, which run between two moves, so one long move would leave to the
 * machine's speed which comes first.
 */
async function pass(clock: Clock, ms: number): Promise<void> {
  for (let passed = 0; passed < ms; passed++) {
    // oxlint-disable-next-line no-await-in-loop -- one millisecond at a time.
    await clock.advance(1);
  }
}

/**
 * boundsOf returns what a load asks for: one row by its id, the rows of one date,
 * or those before a date.
 */
function boundsOf({ where, cursor }: LoadSubsetOptions) {
  const bounds: { id?: unknown; date?: unknown; before?: unknown } = {};
  const handlers = {
    and: () => undefined,
    eq: ([field]: string[], value: unknown) => {
      if (field === "id") bounds.id = value;
      if (field === "date") bounds.date = value;
    },
    lt: (_: string[], value: unknown) => {
      bounds.before = value;
    },
  };
  for (const part of [where, cursor?.whereFrom]) {
    if (part) parseWhereExpression(part, { handlers });
  }
  return bounds;
}

/**
 * openList opens a list of the newest size open rows of a server that holds a
 * row for each of dates, its date its id too. The collection also holds the row
 * held, as mail's holds the conversation the member reads. The server reads a
 * page as it is asked for it, and its answer takes readMs. When coarse, it pages
 * by the load's offset, not by its cursor, and answers with closed rows too.
 */
async function openList(
  clock: Clock,
  {
    dates,
    size,
    held,
    coarse = false,
  }: { dates: number[]; size: number; held?: number; coarse?: boolean },
) {
  const server: Row[] = dates.map((date) => ({ id: date, date, open: true }));
  const newestFirst = (): Row[] =>
    // oxlint-disable-next-line unicorn/no-array-sort -- a copy; tsconfig's lib has no toSorted.
    [...server].sort((one, other) => other.date - one.date);
  const read = (options: LoadSubsetOptions): Row[] => {
    const { id, date, before } = boundsOf(options);
    const { limit = Infinity, offset = 0 } = options;
    if (id !== undefined) return server.filter((row) => row.id === id);
    const all = newestFirst().filter((row) => coarse || row.open);
    if (date !== undefined) return all.filter((row) => row.date === date);
    if (coarse) return all.slice(offset, offset + limit);
    return all.filter((row) => before === undefined || row.date < Number(before)).slice(0, limit);
  };
  const change = (id: number, to: Partial<Row>) => {
    const at = server.findIndex((row) => row.id === id);
    const row = server[at];
    if (!row) throw new Error(`The server has no row ${id}.`);
    const changed = { ...row, ...to };
    server[at] = changed;
    return changed;
  };

  const rows = createCollection(
    queryCollectionOptions({
      queryKey: ["rows"],
      queryClient: new QueryClient(),
      syncMode: "on-demand",
      defaultIndexType: BasicIndex,
      getKey: (row: Row) => row.id,
      queryFn: async ({ meta }) => {
        const answer = read(meta?.loadSubsetOptions ?? {});
        await later(readMs);
        return answer;
      },
      onUpdate: async ({ transaction }) => {
        await later(changeMs);
        for (const { key } of transaction.mutations) {
          void rows.utils.writeUpsert(change(key, { open: false }));
        }
      },
    }),
  );
  rows.createIndex((row) => row.date);
  if (held !== undefined) {
    const one = createLiveQueryCollection((q) =>
      q.from({ row: rows }).where(({ row }) => eq(row.id, held)),
    );
    one.subscribeChanges(() => {});
    await pass(clock, readMs);
  }
  const list = createLiveQueryCollection({
    gcTime: 1,
    query: (q) =>
      q
        .from({ row: rows })
        .where(({ row }) => eq(row.open, true))
        .orderBy(({ row }) => row.date, "desc")
        .limit(size),
  });
  list.subscribeChanges(() => {});
  return {
    /** Closes a row at the server, and in the page once answered. */
    close: async (id: number, answerMs = 0) => {
      const row = change(id, { open: false });
      if (answerMs > 0) await later(answerMs);
      void rows.utils.writeUpsert(row);
    },
    /** Closes a row in the page at once, and at the server changeMs later. */
    archive: (id: number) => void rows.update(id, (row) => void (row.open = false)),
    /** Adds a row at the server, and has the page read all it holds again. */
    add: (date: number) => {
      server.push({ id: date, date, open: true });
      void rows.utils.refetch();
    },
    /** Has the list hold its first count rows. */
    widen: (count: number) => void list.utils.setWindow({ offset: 0, limit: count }),
    shown: () => list.toArray.map((row) => row.id),
    open: () =>
      newestFirst()
        .filter((row) => row.open)
        .map((row) => row.id),
  };
}

type List = Awaited<ReturnType<typeof openList>>;

it.each<{ what: string; happens: (list: List, clock: Clock) => Promise<void> }>([
  {
    what: "a row left, and another was archived, as the first page came",
    happens: async (list, clock) => {
      await pass(clock, readMs + 2);
      void list.close(20);
      list.archive(23);
    },
  },
  {
    what: "two rows left within one read of the first page, and another was archived during the next",
    happens: async (list, clock) => {
      await pass(clock, 100);
      void list.close(24, 5);
      void list.close(23, 26);
      await pass(clock, 27);
      list.archive(21);
    },
  },
])("a list holds every row of the server's, in order, after $what", async ({ happens }) => {
  // Given
  const clock = fakeClock();
  const dates = Array.from({ length: 24 }, (_, n) => n + 1);
  const list = await openList(clock, { dates, size: 6, held: 2 });
  await happens(list, clock);
  await pass(clock, 200);

  // When the member scrolls to its end.
  for (const count of [12, 18, 30]) {
    list.widen(count);
    // oxlint-disable-next-line no-await-in-loop -- each page starts where the last ended.
    await pass(clock, 200);
  }

  // Then
  expect(list.shown()).toEqual(list.open());
});

it("a list fills again after a row left and another came, from a server that pages by offset", async () => {
  // Given
  const clock = fakeClock();
  const list = await openList(clock, { dates: [1, 2, 5, 11], size: 2, coarse: true });
  await pass(clock, 200);
  void list.close(11);
  await pass(clock, 200);

  // When
  list.add(6);
  await pass(clock, 400);

  // Then
  expect(list.shown()).toEqual([6, 5]);
});
