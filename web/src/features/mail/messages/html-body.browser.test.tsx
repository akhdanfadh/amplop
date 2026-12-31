import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { getCurrentSession, listPlaces } from "@/api/generated/amplop";
import { retryOptions } from "@/api/retry";
import { askMaintenanceMs } from "@/api/updating";
import { fakeClock, seconds } from "@/test/clock";
import { messagePath } from "@/test/message-server";
import { testQueryClient } from "@/test/query-client";
import { renderWithQueries } from "@/test/render-with-queries";
import {
  copyThatUpdates,
  data,
  fakeServer,
  holdReads,
  keptOutSession,
  memberSession,
  type Copy,
} from "@/test/server";
import { HtmlBody } from "./html-body";
import { bodyFailed, loadingMessage } from "./text";

// What a body does while amplop updates. The message server that answers its
// frame knows no update: a frame's first load fails there as amplop's 503
// has it fail, and what the page itself asks meets copyThatUpdates.

const fluid = `${messagePath}fluid`;

/**
 * failsFirst returns the address of a body whose first times loads fail.
 */
const failsFirst = (times: number) =>
  `${messagePath}flaky?key=${crypto.randomUUID()}&fails=${times}`;

/**
 * show renders the body at url on a copy in state, with the app's retries,
 * and returns the copy, the server behind it, and the query client.
 */
async function show(url: string, state: Copy["state"] = "ready") {
  const clock = fakeClock();
  const server = fakeServer(memberSession).install();
  const copy = copyThatUpdates(state);
  if (state === "updating") hearUpdate();
  await clock.advance(0);
  const client = testQueryClient(retryOptions);
  await renderWithQueries(<HtmlBody url={url} title="Body" />, client);
  return { client, clock, copy, server };
}

/**
 * hearUpdate has a read of the page's meet the update.
 */
function hearUpdate(): void {
  void getCurrentSession().catch(() => undefined);
}

/**
 * framesFromNow returns a function that says how many frames the page has
 * started from now on, each a load of a body.
 */
function framesFromNow(): () => number {
  let started = 0;
  const watch = new MutationObserver((changes) => {
    for (const node of changes.flatMap(({ addedNodes }) => [...addedNodes]))
      if (node instanceof HTMLIFrameElement) started += 1;
  });
  watch.observe(document.body, { childList: true, subtree: true });
  onTestFinished(() => watch.disconnect());
  return () => started;
}

const frame = () => document.querySelector("iframe");
const words = () => frame()?.contentDocument?.body?.textContent?.trim();
const shown = "Hello, this is a short message.";
const failure = () => page.getByText(bodyFailed);
const tryAgain = () => page.getByRole("button", { name: "Try again" });

describe("HtmlBody while amplop updates", () => {
  it("waits, asking for nothing, and shows the body once amplop is ready", async () => {
    // Given
    const { clock, copy } = await show(fluid, "updating");

    // When
    await seconds(clock, 10);

    // Then a frame would load at once, and show amplop's refusal as a failure.
    expect(frame()).toBeNull();
    expect(failure().query()).toBeNull();
    copy.state = "ready";
    await seconds(clock, 1);
    await expect.poll(words).toBe(shown);
    // It has no height until its load is heard.
    await expect.poll(() => frame()?.clientHeight).toBeGreaterThan(0);
  });

  it("keeps a body it has shown, without loading it again", async () => {
    // Given
    const { clock, copy } = await show(fluid);
    await expect.poll(words).toBe(shown);
    const document = frame()?.contentDocument;

    // When
    copy.state = "updating";
    hearUpdate();
    await seconds(clock, 5);
    copy.state = "ready";
    await seconds(clock, 1);

    // Then
    expect(frame()?.contentDocument).toBe(document);
  });

  it("asks by itself whether amplop updates when it failed, and loads again after it", async () => {
    // Given a body that failed as the old copy stopped, with nothing else on
    // the page that asks amplop.
    const { clock, copy } = await show(failsFirst(1), "gone");
    await expect.element(failure()).toBeVisible();

    // When
    copy.state = "updating";
    await seconds(clock, 5);
    copy.state = "ready";
    await seconds(clock, 2);

    // Then
    await expect.poll(words).toBe(shown);
    await expect.element(failure()).not.toBeInTheDocument();
  });

  it("loads a body once after the update that it failed in", async () => {
    // Given a failed body whose question the update holds.
    const { clock, copy } = await show(failsFirst(1), "gone");
    await expect.element(failure()).toBeVisible();
    copy.state = "updating";
    await seconds(clock, 5);
    const frames = framesFromNow();

    // When
    copy.state = "ready";
    await seconds(clock, 2);

    // Then the question's answer, which comes too, cuts no load off.
    await expect.poll(words).toBe(shown);
    await seconds(clock, 5);
    expect(frames()).toBe(1);
  });

  it("asks again for a later body that fails, though amplop had just said it is ready", async () => {
    // Given a failed body whose question amplop answered.
    const { client, clock, copy, server } = await show(failsFirst(2));
    await expect.poll(() => server.requests).toHaveLength(2);
    await expect.element(tryAgain()).toBeVisible();

    // When another one fails as the old copy stops.
    copy.state = "updating";
    await renderWithQueries(<HtmlBody url={failsFirst(1)} title="Later body" />, client);
    await expect.poll(() => failure().elements()).toHaveLength(2);
    await seconds(clock, 5);
    copy.state = "ready";
    await seconds(clock, 1);

    // Then both load again after the update.
    await expect.poll(() => failure().elements()).toHaveLength(0);
  });

  it("keeps a body that Try again loaded through a later update", async () => {
    // Given
    const { clock, copy, server } = await show(failsFirst(2));
    await expect.poll(() => server.requests).toHaveLength(2);
    await userEvent.click(tryAgain());
    await expect.poll(words).toBe(shown);
    await expect.element(failure()).not.toBeInTheDocument();
    const document = frame()?.contentDocument;

    // When
    copy.state = "updating";
    hearUpdate();
    await seconds(clock, 5);
    copy.state = "ready";
    await seconds(clock, 1);

    // Then
    expect(frame()?.contentDocument).toBe(document);
  });

  it("loads once more by itself when amplop is ready, as after an ordinary restart", async () => {
    // Given a copy that is ready again by the time the page asks.

    // When
    await show(failsFirst(1));

    // Then
    await expect.poll(words).toBe(shown);
    await expect.element(failure()).not.toBeInTheDocument();
  });

  it("stays failed when that load fails too, until Try again, which counts afresh", async () => {
    // Given
    const { clock, server } = await show(failsFirst(3));
    await expect.poll(() => server.requests).toHaveLength(2);
    await seconds(clock, 10);
    await expect.element(tryAgain()).toBeVisible();
    expect(server.requests.map((asked) => asked.path)).toEqual(["/api/v0/ready", "/api/v0/ready"]);

    // When its own load, the third, fails.
    await userEvent.click(tryAgain());

    // Then
    await expect.poll(words).toBe(shown);
  });

  it("holds a pressed Try again until amplop is ready, and then gives the body focus", async () => {
    // Given
    const { clock, copy, server } = await show(failsFirst(2));
    await expect.poll(() => server.requests).toHaveLength(2);
    await expect.element(tryAgain()).toBeVisible();
    copy.state = "updating";
    hearUpdate();
    await seconds(clock, 3);

    // When
    await userEvent.click(tryAgain());
    await seconds(clock, 5);

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toHaveFocus();
    copy.state = "ready";
    await seconds(clock, 1);
    await expect.element(page.getByTitle("Body")).toHaveFocus();
    await expect.poll(words).toBe(shown);
  });
});

/**
 * openedAsItStarts shows a body that failed, whose question to amplop is
 * still open as the tab hears of maintenance, and then that amplop is ready.
 */
async function openedAsItStarts() {
  const { clock, server } = await show(failsFirst(1));
  const ready = holdReads(server, "/api/v0/ready");
  server.on("GET", "/api/v0/places", () => data({ places: [] }));
  await expect.element(failure()).toBeVisible();
  server.session = keptOutSession;
  void listPlaces().catch(() => undefined);
  await seconds(clock, 1);
  ready.resolve();
  await seconds(clock, 60);
  return { clock, server };
}

describe("HtmlBody while maintenance keeps the member out", () => {
  it("says that a body opened as it started loads", async () => {
    // When a body opens as maintenance starts.
    await openedAsItStarts();

    // Then no frame loads, which would show the refusal as a failure.
    await expect.element(page.getByText(loadingMessage)).toBeVisible();
    expect(failure().query()).toBeNull();
    expect(page.getByRole("button").query()).toBeNull();
    expect(frame()).toBeNull();
  });

  it("shows a body opened as it started after the end", async () => {
    // Given
    const { clock, server } = await openedAsItStarts();
    await expect.element(page.getByText(loadingMessage)).toBeVisible();

    // When
    server.session = memberSession;
    await seconds(clock, askMaintenanceMs / 1_000);

    // Then
    await expect.poll(words).toBe(shown);
  });
});
