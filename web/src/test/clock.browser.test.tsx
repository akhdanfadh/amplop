import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { fakeClock } from "./clock";
import { waitFor } from "./wait";

/**
 * frames resolves after n animation frames, which run on the real clock.
 */
async function frames(n: number): Promise<void> {
  for (let left = n; left > 0; left -= 1) {
    // oxlint-disable-next-line eslint/no-await-in-loop -- one frame after another.
    await new Promise((resolve) => requestAnimationFrame(resolve));
  }
}

/**
 * leaked records whether a zero-delay timer from an ended test ran.
 */
let leaked = false;

describe("fakeClock", () => {
  it("is moved by no retrying wait, and runs a timer due now while one waits", async () => {
    const clock = fakeClock();
    const start = Date.now();
    let fired = false;
    setTimeout(() => {
      fired = true;
    }, 300);
    let dueNowRan = false;
    setTimeout(() => {
      dueNowRan = true;
    }, 0);

    // Each wait fails its first looks, the looks that moved the clock.
    let polled = 0;
    await expect.poll(() => (polled += 1)).toBeGreaterThanOrEqual(3);
    let checked = 0;
    await waitFor(() => {
      checked += 1;
      expect(checked).toBeGreaterThanOrEqual(3);
    });
    const later = document.createElement("p");
    later.textContent = "Drawn some frames later";
    void frames(10).then(() => document.body.append(later));
    await expect.element(page.getByText("Drawn some frames later")).toBeInTheDocument();
    later.remove();

    expect(Date.now()).toBe(start);
    expect(fired).toBe(false);
    expect(dueNowRan).toBe(true);
    await clock.advance(300);
    expect(fired).toBe(true);
  });

  it("never runs a zero-delay timer that another cleared first", async () => {
    const clock = fakeClock();
    const ran: string[] = [];
    let second: ReturnType<typeof setTimeout> | undefined = undefined;
    setTimeout(() => {
      ran.push("first");
      clearTimeout(second);
    }, 0);
    second = setTimeout(() => ran.push("second"), 0);

    await clock.advance(0);
    expect(ran).toEqual(["first"]);
  });

  it("runs zero-delay timers in a browser's order, each one's microtasks before the next", async () => {
    const clock = fakeClock();
    const ran: string[] = [];
    setTimeout(() => {
      ran.push("A");
      void Promise.resolve().then(() => ran.push("A's microtask"));
    }, 0);
    setTimeout(() => ran.push("B"), 0);

    await clock.advance(0);
    expect(ran).toEqual(["A", "A's microtask", "B"]);
  });

  it("has run, when advance returns, a zero-delay timer a timer set during it", async () => {
    const clock = fakeClock();
    const start = Date.now();
    const ran: string[] = [];
    setTimeout(() => {
      setTimeout(() => ran.push("child"), 0);
    }, 100);

    await clock.advance(100);
    expect(ran).toEqual(["child"]);
    expect(Date.now()).toBe(start + 100);
  });

  it("runs a delay under 1 ms as a zero-delay timer, with no advance", async () => {
    fakeClock();
    let ran = false;
    setTimeout(() => {
      ran = true;
    }, 0.5);

    await expect.poll(() => ran).toBe(true);
  });

  it("is moved by no action on an element", async () => {
    fakeClock();
    const start = Date.now();
    const button = document.createElement("button");
    button.textContent = "Drawn some frames later";
    void frames(20).then(() => document.body.append(button));

    await userEvent.click(page.getByRole("button", { name: "Drawn some frames later" }));
    button.remove();
    expect(Date.now()).toBe(start);
  });

  it("leaves a zero-delay timer pending at its end", () => {
    fakeClock();
    setTimeout(() => {
      leaked = true;
    }, 0);
    expect(leaked).toBe(false);
  });

  it("does not run a zero-delay timer an ended test left pending", async () => {
    await frames(2);
    expect(leaked).toBe(false);
  });

  it("refuses a second fake clock in one test", () => {
    fakeClock();
    expect(() => fakeClock()).toThrow("fakeClock() is called once a test.");
  });
});
