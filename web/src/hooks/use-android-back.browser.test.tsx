import { useState, type ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render, renderHook } from "vitest-browser-react";
import { androidBack } from "@/test/android-back";
import { fakeClock } from "@/test/clock";
import { messagePath } from "@/test/message-server";
import { hearBackInFrames, useAndroidBack } from "./use-android-back";

/**
 * Page opens a panel, which Android's Back closes.
 */
function Page(): ReactElement {
  const [isOpen, setIsOpen] = useState(false);
  useAndroidBack(isOpen, () => setIsOpen(false));
  return (
    <>
      <button type="button" onClick={() => setIsOpen(!isOpen)}>
        Panel
      </button>
      {isOpen && <p>Open</p>}
    </>
  );
}

/**
 * Sending is a dialog over a list, both open: Back closes the list, but not the
 * dialog, which refuses, as one that sends does.
 */
function Sending(): ReactElement {
  const [isListOpen, setIsListOpen] = useState(true);
  useAndroidBack(isListOpen, () => setIsListOpen(false));
  useAndroidBack(true, () => {});
  return <p>{isListOpen ? "List" : "No list"}</p>;
}

const button = page.getByRole("button", { name: "Panel" });
const panel = page.getByText("Open");

/**
 * pressOnNextKey has the next key on the focused button press it, as a page
 * that hears Escape itself does.
 */
function pressOnNextKey(): void {
  const element = button.element();
  if (!(element instanceof HTMLElement)) throw new Error("No button.");
  element.addEventListener("keydown", () => element.click(), { once: true });
}

/**
 * openFrame puts a frame beside the page and returns it with its window.
 */
function openFrame() {
  const frame = document.createElement("iframe");
  document.body.append(frame);
  onTestFinished(() => frame.remove());
  const view = frame.contentDocument?.defaultView;
  if (!view) throw new Error("No frame.");
  return { frame, view };
}

/**
 * notesErrors returns what is called for each uncaught error of the page.
 */
function notesErrors() {
  const failed = vi.fn<() => void>();
  window.addEventListener("error", failed);
  onTestFinished(() => window.removeEventListener("error", failed));
  return failed;
}

describe("useAndroidBack", () => {
  it("closes what is open on Back, also once opened again, and takes no Back while closed", async () => {
    // Given
    const clock = fakeClock();
    const back = androidBack();
    await render(<Page />);
    await userEvent.dblClick(button);
    await expect.element(panel).not.toBeInTheDocument();
    await userEvent.click(button);
    await expect.element(panel).toBeVisible();

    // When
    const isTaken = back();

    // Then
    expect(isTaken).toBe(true);
    await expect.element(panel).not.toBeInTheDocument();
    await clock.advance(100);
    expect(back()).toBe(false);
  });

  it("takes no Back once closed another way", async () => {
    // Given
    const back = androidBack();
    await render(<Page />);
    await userEvent.click(button);
    await expect.element(panel).toBeVisible();

    // When
    await userEvent.click(button);

    // Then
    await expect.element(panel).not.toBeInTheDocument();
    expect(back()).toBe(false);
  });

  it("takes no Back once its page has gone", async () => {
    // Given
    const back = androidBack();
    const { unmount } = await render(<Page />);
    await userEvent.click(button);
    await expect.element(panel).toBeVisible();

    // When
    await unmount();

    // Then
    expect(back()).toBe(false);
  });

  it("closes nothing under what refuses to close, however often Back is pressed", async () => {
    // Given
    const back = androidBack();
    await render(<Sending />);

    // When
    const areTaken = [back(), back(), back()];

    // Then
    expect(areTaken).toEqual([true, true, true]);
    await expect.element(page.getByText("List", { exact: true })).toBeVisible();
  });

  it("leaves Escape alone, and still closes on the Back after it", async () => {
    // Given
    const back = androidBack();
    await render(<Page />);
    await userEvent.click(button);
    await expect.element(panel).toBeVisible();

    // When: real keys, which the browser itself turns into close requests.
    await userEvent.keyboard("{Escape}");
    await userEvent.keyboard("{Escape}");

    // Then
    await expect.element(panel).toBeVisible();
    await expect.poll(() => back()).toBe(true);
    await expect.element(panel).not.toBeInTheDocument();
  });

  it("takes no Back once Escape itself has closed it", async () => {
    // Given: a page that closes on the key, as one that hears Escape does.
    const clock = fakeClock();
    const back = androidBack();
    await render(<Page />);
    await userEvent.click(button);
    await expect.element(panel).toBeVisible();
    pressOnNextKey();

    // When
    await userEvent.keyboard("{Escape}");
    await expect.element(panel).not.toBeInTheDocument();

    // Then: nor once the key is over.
    await clock.advance(100);
    expect(back()).toBe(false);
  });

  it("leaves open what Escape itself has opened, and closes it on the Back after", async () => {
    // Given
    const back = androidBack();
    await render(<Page />);
    button.element().focus();
    pressOnNextKey();

    // When: a real key, which the browser itself turns into a close request.
    await userEvent.keyboard("{Escape}");

    // Then
    await expect.poll(() => back()).toBe(true);
    await expect.element(panel).not.toBeInTheDocument();
  });

  it("takes no Back after an Escape pressed once it has closed", async () => {
    // Given
    const clock = fakeClock();
    const back = androidBack();
    await render(<Page />);
    await userEvent.click(button);
    await expect.poll(() => back()).toBe(true);
    await expect.element(panel).not.toBeInTheDocument();

    // When
    await userEvent.keyboard("{Escape}");
    await clock.advance(100);

    // Then
    expect(back()).toBe(false);
  });

  it("takes the Back right after another key", async () => {
    // Given
    const back = androidBack();
    await render(<Page />);
    await userEvent.click(button);
    await expect.element(panel).toBeVisible();

    // When: in one task.
    button.element().dispatchEvent(new KeyboardEvent("keydown", { key: "a", bubbles: true }));
    const isTaken = back();

    // Then
    expect(isTaken).toBe(true);
  });

  it("does nothing in a browser without CloseWatcher", async () => {
    // Given: stubbed first, so that the cleanup puts it back.
    const clock = fakeClock();
    vi.stubGlobal("CloseWatcher", undefined);
    Reflect.deleteProperty(window, "CloseWatcher");
    const failed = notesErrors();
    await render(<Page />);

    // When
    await userEvent.click(button);

    // Then: nor does it fail a moment later.
    await expect.element(panel).toBeVisible();
    await clock.advance(100);
    expect(failed).not.toHaveBeenCalled();
  });
});

describe("hearBackInFrames", () => {
  it("closes what is open on Back while focus is in a frame, also once opened again", async () => {
    // Given: a frame that is there before anything opens.
    const { view } = openFrame();
    const back = androidBack(view);
    await render(<Page />);
    await userEvent.click(button);
    await expect.poll(() => back()).toBe(true);
    await expect.element(panel).not.toBeInTheDocument();
    expect(back()).toBe(false);

    // When
    await userEvent.click(button);
    await expect.element(panel).toBeVisible();

    // Then
    await expect.poll(() => back()).toBe(true);
    await expect.element(panel).not.toBeInTheDocument();
  });

  it("hears Back in a frame that comes while something is open", async () => {
    // Given
    const [back, backInEarlier] = [androidBack(), androidBack(openFrame().view)];
    await render(<Sending />);
    await expect.poll(() => back()).toBe(true);
    const backInFrame = androidBack(openFrame().view);

    // When
    hearBackInFrames();

    // Then: each time, as what is open refuses to close.
    expect([backInFrame(), backInFrame(), backInEarlier(), back()]).toEqual(Array(4).fill(true));
    await expect.element(page.getByText("List", { exact: true })).toBeVisible();
  });

  it("closes once on one Back after a frame has come", async () => {
    // Given
    const back = androidBack();
    const close = vi.fn<() => void>();
    await renderHook(() => useAndroidBack(true, close));
    await expect.poll(() => back()).toBe(true);
    close.mockClear();
    openFrame();
    hearBackInFrames();

    // When
    back();

    // Then
    expect(close).toHaveBeenCalledOnce();
  });

  it("takes no Back in a frame that comes while nothing is open", async () => {
    // Given
    const { view } = openFrame();
    const [back, backInFrame] = [androidBack(), androidBack(view)];

    // When
    hearBackInFrames();

    // Then
    expect([back(), backInFrame()]).toEqual([false, false]);
  });

  it("takes no Back in a frame that comes after what was open has closed", async () => {
    // Given
    const back = androidBack();
    await render(<Page />);
    await userEvent.click(button);
    await expect.poll(() => back()).toBe(true);
    await expect.element(panel).not.toBeInTheDocument();
    const backInFrame = androidBack(openFrame().view);

    // When
    hearBackInFrames();

    // Then
    expect([back(), backInFrame()]).toEqual([false, false]);
  });

  it("leaves Escape alone in a frame too", async () => {
    // Given
    const clock = fakeClock();
    const { view } = openFrame();
    const back = androidBack(view);
    await render(<Page />);
    await userEvent.click(button);
    await expect.element(panel).toBeVisible();
    await clock.advance(100);
    view.focus();

    // When: a real key, which the browser itself turns into a close request.
    await userEvent.keyboard("{Escape}");

    // Then
    await clock.advance(100);
    await expect.element(panel).toBeVisible();
    expect(back()).toBe(true);
    await expect.element(panel).not.toBeInTheDocument();
  });

  it("goes on hearing Back in the page once a frame has gone", async () => {
    // Given
    const clock = fakeClock();
    const { frame } = openFrame();
    const back = androidBack();
    const failed = notesErrors();
    await render(<Page />);
    await userEvent.click(button);
    await expect.element(panel).toBeVisible();

    // When: all watchers are made anew after it.
    frame.remove();
    await userEvent.keyboard("{Escape}");
    await clock.advance(100);

    // Then
    expect(failed).not.toHaveBeenCalled();
    expect(back()).toBe(true);
    await expect.element(panel).not.toBeInTheDocument();
  });

  it("goes on hearing Back in the page and the other frames once a refused page replaces a frame's", async () => {
    // Given: a document that keeps a window, the other page's, as in Firefox.
    const clock = fakeClock();
    const { frame, view } = openFrame();
    Object.defineProperty(view.document, "defaultView", { get: () => frame.contentWindow });
    const [back, backInOther] = [androidBack(), androidBack(openFrame().view)];
    const failed = notesErrors();
    await render(<Sending />);
    await expect.poll(() => back()).toBe(true);
    const replaced = new Promise((done) => {
      frame.addEventListener("load", done, { once: true });
    });

    // When: all watchers are made anew after it.
    frame.src = `${messagePath}error`;
    await replaced;
    await userEvent.keyboard("{Escape}");
    await clock.advance(100);

    // Then
    expect(failed).not.toHaveBeenCalled();
    expect([back(), backInOther()]).toEqual([true, true]);
  });
});
