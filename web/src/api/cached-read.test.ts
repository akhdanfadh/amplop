import { describe, expect, it } from "vite-plus/test";
import { fakeClock } from "@/test/clock";
import { testQueryClient } from "@/test/query-client";
import { settled } from "@/test/settled";
import { cachedRead } from "./cached-read";
import { ApiError } from "./transport";
import { currentReadiness, heardUpdating } from "./updating";

describe("cachedRead", () => {
  it("answers from memory, though marked, also before the update shows", async () => {
    // Given an answer marked out of date, and amplop's first refusal.
    const clock = fakeClock();
    const client = testQueryClient();
    const queryKey = ["labels"];
    client.setQueryData(queryKey, "read before");
    void client.invalidateQueries({ queryKey });
    const refusal = new ApiError("http", { status: 503 });
    heardUpdating(refusal, async () => refusal);
    expect(currentReadiness()).toBe("waiting");

    // When, with a new read held as transport holds it.
    const read = settled(
      cachedRead(client, { queryKey, queryFn: () => new Promise<string>(() => {}) }),
    );
    await clock.advance(0);

    // Then
    expect(read).toEqual({ as: "done", value: "read before" });
  });
});
