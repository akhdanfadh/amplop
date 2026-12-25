import { describe, expect, it } from "vite-plus/test";
import { renderHook } from "vitest-browser-react";
import { useReadFailure } from "./read-failure";

type Read = Parameters<typeof useReadFailure<Error>>[0];

const error = new Error("amplop isn't answering");

/**
 * failed is a read without data that failed with error at errorUpdatedAt.
 */
const failed = (errorUpdatedAt: number): Read => ({
  error,
  errorUpdatedAt,
  isPending: false,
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
    expect(result.current).toMatchObject({ error, retrying: true });
  });
});
