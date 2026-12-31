import { afterEach, describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { renderHook } from "vitest-browser-react";
import { useAndroidBack } from "@/hooks/use-android-back";
import { androidBack } from "@/test/android-back";
import { fakeClock } from "@/test/clock";
import { messagePath, sessionCookie } from "@/test/message-server";
import { watch, type FrameState } from "./frame";

/**
 * The frames a test made, with what stops watching each.
 */
const mounted: { frame: HTMLIFrameElement; stop: () => void }[] = [];

afterEach(() => {
  for (const { frame, stop } of mounted.splice(0)) {
    stop();
    frame.remove();
  }
});

/**
 * show watches a frame width pixels wide showing the test body name, and
 * returns it with the states it reported.
 */
function show(name: string, width = 480) {
  // No sandbox attribute: the body's own Content-Security-Policy header,
  // which the fake server sends as the real one does, sandboxes it.
  const frame = document.createElement("iframe");
  frame.style.width = `${width}px`;
  frame.style.border = "0";
  frame.style.display = "block";
  frame.src = messagePath + name;
  const states: FrameState[] = [];
  document.body.append(frame);
  mounted.push({ frame, stop: watch(frame, (state) => states.push(state)) });
  return { frame, states };
}

/**
 * A watched frame, with the states it reported.
 */
type View = ReturnType<typeof show>;

/**
 * shown waits until frame shows its body, and returns the body's root.
 */
async function shown(view: View): Promise<HTMLElement> {
  await expect.poll(() => view.states).toEqual(["shown"]);
  const root = view.frame.contentDocument?.documentElement;
  if (!root) throw new Error("the frame shows no document");
  return root;
}

function zoom(root: HTMLElement): number {
  return Number(getComputedStyle(root).zoom);
}

/**
 * secondClick is the second click of a mouse's double click.
 */
function secondClick(): PointerEvent {
  return new PointerEvent("click", { bubbles: true, cancelable: true, detail: 2 });
}

describe("watch", () => {
  it("fits the frame to the body, which runs no script", async () => {
    const view = show("script");
    const root = await shown(view);

    // The body asks for 100% of the frame plus padding, which would never
    // fit; it is as tall as its text instead.
    expect(view.frame.offsetHeight).toBe(root.scrollHeight);
    expect(view.frame.offsetHeight).toBeLessThan(150);
    expect(Reflect.get(window, "scriptRan")).toBeUndefined();
  });

  it("lets the second click of a double click press nothing in the body", async () => {
    // Given
    const root = await shown(show("fluid"));
    const click = secondClick();

    // When
    root.querySelector("p")?.dispatchEvent(click);

    // Then
    expect(click.defaultPrevented).toBe(true);
  });

  it("leaves the body's clicks alone once stopped", async () => {
    // Given
    const root = await shown(show("fluid"));
    mounted.at(-1)?.stop();
    const click = secondClick();

    // When
    root.querySelector("p")?.dispatchEvent(click);

    // Then
    expect(click.defaultPrevented).toBe(false);
  });

  it("hands a key pressed in the body to the page, and keeps one the page takes from the browser", async () => {
    // Given
    const root = await shown(show("fluid"));
    const heard: KeyboardEvent[] = [];
    const take = (event: KeyboardEvent) => {
      heard.push(event);
      if (event.key === "z") event.preventDefault();
    };
    document.addEventListener("keydown", take);
    const held = { ctrlKey: true, metaKey: true, altKey: true, shiftKey: true, repeat: true };
    const keys = [
      { key: "z", code: "KeyZ", ...held },
      { key: "x", code: "KeyX", repeat: false },
    ];

    // When
    const left = keys.map((key) =>
      root.dispatchEvent(
        new KeyboardEvent("keydown", { bubbles: true, cancelable: true, detail: 1, ...key }),
      ),
    );

    // Then
    document.removeEventListener("keydown", take);
    expect(heard).toMatchObject(keys);
    // A copy of the whole event, not of its named fields, would keep detail.
    expect(heard.map((key) => key.detail)).toEqual([0, 0]);
    expect(left).toEqual([false, true]);
  });

  it("has Android's Back heard while focus is in a body that comes while something is open", async () => {
    // Given: the clock stands still, so the body shows at the frame's load event,
    // which the document hears first.
    fakeClock();
    const back = androidBack();
    await renderHook(() => useAndroidBack(true, () => {}));
    await expect.poll(() => back()).toBe(true);
    let backInBody: (() => boolean) | undefined;
    const noteBody = ({ target }: Event) => {
      const body = target instanceof HTMLIFrameElement && target.contentDocument?.defaultView;
      if (body) backInBody = androidBack(body);
    };
    document.addEventListener("load", noteBody, { capture: true });
    onTestFinished(() => document.removeEventListener("load", noteBody, { capture: true }));

    // When
    await shown(show("fluid"));

    // Then
    expect(backInBody?.()).toBe(true);
  });

  it("hands over no key once it stops watching", async () => {
    // Given
    const view = show("fluid");
    const root = await shown(view);
    const heard = vi.fn<() => void>();
    view.frame.addEventListener("keydown", heard);
    const press = () => root.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true }));
    press();
    expect(heard).toHaveBeenCalledOnce();

    // When
    mounted.find(({ frame }) => frame === view.frame)?.stop();

    // Then
    press();
    expect(heard).toHaveBeenCalledOnce();
  });

  it("keeps mail that fits at its full size", async () => {
    const root = await shown(show("fluid"));

    expect(zoom(root)).toBe(1);
  });

  it("scales mail wider than the frame to fit it", async () => {
    const view = show("wide600");
    const root = await shown(view);

    // 600 px of table plus the body's 8 px margin, in 480 px.
    expect(zoom(root)).toBeCloseTo(480 / 608, 2);
    await expect.poll(() => root).not.toScrollSideways();
    expect(view.frame.offsetHeight).toBe(root.scrollHeight);
  });

  it("scrolls mail far too wide sideways, shrunk, inside the frame", async () => {
    const view = show("wide1200");
    const root = await shown(view);

    expect(zoom(root)).toBeLessThan(1);
    await expect.poll(() => root).toScrollSideways();
    // NOTE: headless Chromium hides scroll bars, so the room fit makes for
    // one below the body is seen only in a headed browser.
    expect(view.frame.offsetHeight).toBe(root.scrollHeight);
  });

  it("scrolls mail far too wide sideways, shrunk, even when it hides its overflow", async () => {
    const view = show("hiddenOverflow");
    const root = await shown(view);

    expect(zoom(root)).toBeLessThan(1);
    await expect.poll(() => root).toScrollSideways();
    // A script could scroll a hidden overflow; a member could not.
    expect(root).toHaveStyle("overflow-x: auto");
  });

  it("refits mail that fixes its root's width when the frame changes", async () => {
    const view = show("fixedRoot");
    const root = await shown(view);
    expect(zoom(root)).toBeCloseTo(0.8, 2);

    view.frame.style.width = "700px";

    await expect.poll(() => zoom(root)).toBe(1);
  });

  it("shows a body while one of its images never arrives", async () => {
    const root = await shown(show("slowImage"));

    // The load event, which waits for every image, has not come.
    expect(root.querySelector("img")?.complete).toBe(false);
  });

  it("refits mail an image widens after it is shown", async () => {
    const root = await shown(show("lateBanner"));
    expect(zoom(root)).toBe(1);

    await fetch(`${messagePath}release-late`);

    await expect.poll(() => zoom(root)).toBeLessThan(1);
  });

  it("returns scaled mail to full size when the frame widens", async () => {
    const view = show("wide600");
    const root = await shown(view);

    view.frame.style.width = "700px";

    await expect.poll(() => zoom(root)).toBe(1);
  });

  it("grows the frame as the body grows", async () => {
    const view = show("details");
    const root = await shown(view);
    const closed = view.frame.offsetHeight;

    root.querySelector("details")?.setAttribute("open", "");

    await expect.poll(() => view.frame.offsetHeight).toBeGreaterThan(closed + 400);
  });

  it("shrinks the frame as the body shrinks", async () => {
    const view = show("details");
    const root = await shown(view);
    const closed = view.frame.offsetHeight;
    const details = root.querySelector("details");
    details?.setAttribute("open", "");
    await expect.poll(() => view.frame.offsetHeight).toBeGreaterThan(closed);

    details?.removeAttribute("open");

    await expect.poll(() => view.frame.offsetHeight).toBe(closed);
  });

  it.each([
    {
      change: "the frame's width changes",
      make: ({ frame }: View) => {
        frame.style.width = "400px";
      },
    },
    {
      change: "an image arrives",
      make: () => {
        void fetch(`${messagePath}release-late`);
      },
    },
    {
      change: "a details element opens",
      make: ({ frame }: View) => {
        frame.contentDocument?.querySelector("details")?.setAttribute("open", "");
      },
    },
  ])("keeps the page scrolled in long mail when $change", async ({ make }) => {
    // Given
    const view = show("long");
    await shown(view);
    const before = view.frame.offsetHeight;
    window.scrollTo(0, 1000);

    // When
    make(view);

    // Then
    await expect.poll(() => view.frame.offsetHeight).not.toBe(before);
    expect(window.scrollY).toBe(1000);
  });

  it("leaves no gap below long mail that gets shorter", async () => {
    // Given
    const view = show("long");
    await shown(view);
    const before = view.frame.offsetHeight;
    const gap = () =>
      document.body.getBoundingClientRect().bottom - view.frame.getBoundingClientRect().bottom;
    const gapBefore = gap();

    // When
    view.frame.style.width = "400px";

    // Then
    await expect.poll(() => view.frame.offsetHeight).toBeLessThan(before);
    expect(gap()).toBeCloseTo(gapBefore, 0);
  });

  it("loads an inline image with the session cookie", async () => {
    // Strict, as amplop's session cookie is: a frame of another origin would
    // not send it.
    document.cookie = `${sessionCookie}; path=/; SameSite=Strict`;
    const root = await shown(show("image"));
    const image = root.querySelector("img");

    await expect.poll(() => image?.complete && image.naturalWidth).toBe(1);
  });

  it("fails on an error answer, which the frame is refused", async () => {
    const view = show("error");

    await expect.poll(() => view.states).toEqual(["failed"]);
  });

  it("fails on a JSON answer, which the frame shows as text", async () => {
    // When
    const view = show("json");

    // Then
    await expect.poll(() => view.states).toEqual(["failed"]);
  });

  it("fails on a body that never finishes", async () => {
    // Only the date, not fakeClock: moving that 16 s would run the frame's
    // 100 ms poll 160 times; the poll keeps its real timer.
    // oxlint-disable-next-line vitest/no-restricted-vi-methods -- only the date is fake, so no wait moves a timer.
    vi.useFakeTimers({ toFake: ["Date"] });
    const view = show("stall");
    await expect.poll(() => view.frame.contentDocument?.body?.textContent).toContain("start");
    expect(view.states).toEqual([]);

    vi.setSystemTime(Date.now() + 16_000);

    await expect.poll(() => view.states).toEqual(["failed"]);
  });

  it("fails when another page replaces the body", async () => {
    const view = show("fluid");
    await shown(view);

    view.frame.src = `${messagePath}details`;

    await expect.poll(() => view.states).toEqual(["shown", "failed"]);
  });

  it("fails when an error answer, which the frame is refused, replaces the body", async () => {
    // Given
    const view = show("fluid");
    await shown(view);

    // When: as when a member reloads the frame, and amplop refuses it.
    view.frame.src = `${messagePath}error`;

    // Then
    await expect.poll(() => view.states).toEqual(["shown", "failed"]);
  });
});
