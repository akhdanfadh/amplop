import { expect, inject, it } from "vite-plus/test";
import { commands } from "vite-plus/test/browser/context";

/**
 * How many requests a page keeps going while the addresses change. Far more
 * than the 6 connections Chromium keeps to one host over HTTP/1.1, so that
 * many wait, which is what fails. Each asks for an address of its own: with
 * one address for all, none was lost, with the container or without it.
 */
const requestsAtATime = 30;

// Only a plain false skips it: when vite.config.ts stops providing the value,
// it runs, and fails on Linux where the browser is not in a container.
it.skipIf(inject("browserInContainer") === false)(
  "loses no request while a container's network comes and goes on the machine",
  async () => {
    // Given
    let going = true;
    let sent = 0;
    let lost = 0;
    const requests = Array.from({ length: requestsAtATime }, async () => {
      // oxlint-disable-next-line no-unmodified-loop-condition -- the test ends it, after the change.
      while (going) {
        // oxlint-disable-next-line no-await-in-loop -- one request after another in each.
        await fetch(`/?${sent++}`).then(
          (response) => response.text(),
          () => lost++,
        );
      }
    });

    // When
    await commands.changeAddresses();

    // Then
    going = false;
    await Promise.all(requests);
    expect(lost).toBe(0);
  },
);
