import { describe, expect, it, vi } from "vite-plus/test";
import { renderHook } from "vitest-browser-react";
import { joinFailures, useReadFailure, type ReadFailure } from "./read-failure";

type Read = Parameters<typeof useReadFailure<Error>>[0];

const error = new Error("amplop isn't answering");

/**
 * failed is a read without data that failed with error at errorUpdatedAt.
 */
const failed = (errorUpdatedAt: number): Read => ({
  error,
  errorUpdatedAt,
  isPending: false,
  isPlaceholderData: false,
  fetchStatus: "idle",
  refetch: () => Promise.reject(error),
});

/**
 * again is that read as it runs again, when TanStack Query drops the error.
 */
const again = (errorUpdatedAt: number): Read => ({
  ...failed(errorUpdatedAt),
  error: null,
  isPending: true,
  fetchStatus: "fetching",
});

describe("useReadFailure", () => {
  // Through the hook alone: no screen shows this, as the API client makes a
  // new error for each failure.
  it("keeps a failure that repeats the last one's error, as the read runs again", async () => {
    // Given
    const { result, rerender } = await renderHook((read?: Read) =>
      useReadFailure(read ?? failed(1)),
    );
    await rerender(failed(2));

    // When
    await rerender(again(2));

    // Then
    expect(result.current).toMatchObject({ error, retrying: "running" });
  });
});

describe("joinFailures", () => {
  const other = new Error("the connection dropped");
  const none: ReadFailure<Error> = { error: null, retrying: false, retry: () => undefined };
  const waits: ReadFailure<Error> = { ...none, error, retrying: "paused" };
  const runs: ReadFailure<Error> = { ...none, error, retrying: "running" };

  it.each([
    { title: "neither is tried again", first: none, second: none, retrying: false },
    { title: "one waits", first: none, second: waits, retrying: "paused" },
    { title: "one runs and one waits", first: waits, second: runs, retrying: "running" },
  ])("when $title, says $retrying", ({ first, second, retrying }) => {
    // When
    const joined = joinFailures(first, second);

    // Then
    expect(joined.retrying).toBe(retrying);
  });

  it.each([
    { title: "the first", fails: [true, false] },
    { title: "the second", fails: [false, true] },
    { title: "both", fails: [true, true] },
  ])("reads again only what failed, when that is $title", ({ fails }) => {
    // Given
    const [first, second] = fails.map((broken) => ({
      ...none,
      error: broken ? error : null,
      retry: vi.fn<() => void>(),
    }));

    // When
    joinFailures(first, second).retry();

    // Then
    expect([first, second].map(({ retry }) => retry.mock.calls.length > 0)).toEqual(fails);
  });

  it.each([
    { title: "the first's where both failed", first: error, second: other, shown: error },
    { title: "the second's where it alone failed", first: null, second: other, shown: other },
  ])("shows $title", ({ first, second, shown }) => {
    // When
    const joined = joinFailures({ ...none, error: first }, { ...none, error: second });

    // Then
    expect(joined.error).toBe(shown);
  });
});
