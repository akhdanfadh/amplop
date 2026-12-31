import { describe, expect, it } from "vite-plus/test";
import { fakeClock } from "@/test/clock";
import { testQueryClient } from "@/test/query-client";
import { settled } from "@/test/settled";
import { cachedRead } from "./cached-read";
import { ApiError } from "./transport";
import { currentReadiness, heardKeptOut, heardUpdating } from "./updating";

describe("cachedRead", () => {
  it.each([
    {
      when: "before the update shows",
      state: "waiting",
      hear: () => {
        const refusal = new ApiError("http", { status: 503 });
        heardUpdating(refusal, async () => refusal);
      },
    },
    {
      when: "while maintenance keeps the member out",
      state: "maintenance",
      hear: () => heardKeptOut(async () => true),
    },
  ])("answers from memory, though marked, also $when", async ({ state, hear }) => {
    // Given an answer marked out of date, and what holds a new read.
    const clock = fakeClock();
    const client = testQueryClient();
    const queryKey = ["labels"];
    client.setQueryData(queryKey, "read before");
    void client.invalidateQueries({ queryKey });
    hear();
    expect(currentReadiness()).toBe(state);

    // When, with a new read held as transport holds it.
    const read = settled(
      cachedRead(client, { queryKey, queryFn: () => new Promise<string>(() => {}) }),
    );
    await clock.advance(0);

    // Then
    expect(read).toEqual({ as: "done", value: "read before" });
  });
});
