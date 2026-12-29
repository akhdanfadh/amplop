import { describe, expect, it } from "vite-plus/test";
import { getHealth } from "@/api/generated/amplop";
import { currentReadiness } from "@/api/updating";
import { fakeClock } from "./clock";
import { copyThatUpdates, fakeServer } from "./server";

// What setup.ts puts back after each test: the second test here finds what the
// first one left.

describe("the cleanup after a test", () => {
  it("lets a test end while amplop updates and a read waits for it", async () => {
    // Given
    const clock = fakeClock();
    fakeServer().install();
    copyThatUpdates("updating");

    // When
    void getHealth().catch(() => undefined);
    await clock.advance(0);

    // Then
    expect(currentReadiness()).toBe("waiting");
  });

  it("leaves amplop ready to the next one", async () => {
    // When the read of the test before has gone, which waited until ready.
    await fakeClock().advance(0);

    // Then
    expect(currentReadiness()).toBe("ready");
  });
});
