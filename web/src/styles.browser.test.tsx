import { RouterProvider } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, onTestFinished } from "vite-plus/test";
import { cdp, page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Dialog, DialogTitle } from "@/components/ui/dialog";
import { appRouter } from "@/test/app-router";
import { listedAccount, mailApi } from "@/test/mail-api";
import { contrast, markContrast, textContrast } from "@/test/contrast";

/**
 * The surfaces any text or mark may be drawn on. A surface that only its
 * own text token is drawn on, e.g. `primary`, is listed with that token.
 */
const surfaces = [
  "background",
  "card",
  "popover",
  "sidebar",
  "muted",
  "secondary",
  "accent",
  "selection",
];

/**
 * Each text token with the surfaces it is drawn on.
 */
const textPairs: [token: string, on: string[]][] = [
  ["foreground", [...surfaces, "highlight"]],
  ["muted-foreground", surfaces],
  // A list row's surfaces: the page, hovered, and open.
  ["read-foreground", ["background", "accent", "selection"]],
  // A link.
  ["primary", surfaces],
  ["primary-foreground", ["primary", "primary-hover"]],
  ["logo-ink", ["background", "sidebar", "muted"]],
  ["card-foreground", ["card"]],
  ["popover-foreground", ["popover"]],
  ["secondary-foreground", ["secondary"]],
  ["accent-foreground", ["accent"]],
  ["sidebar-foreground", ["sidebar"]],
  ["sidebar-accent-foreground", ["sidebar-accent"]],
  // A status with no tint, e.g. StatusWord or a field's error.
  ["destructive", surfaces],
  ["success", surfaces],
  ["warning", surfaces],
  ["info", surfaces],
  // The tooltip.
  ["background", ["foreground"]],
];

const destructiveTintClass = "bg-destructive/8 dark:bg-destructive/12";
/**
 * A hovered destructive button's tint, one step stronger.
 */
const destructiveHoverTintClass = "bg-destructive/12 dark:bg-destructive/16";
/**
 * A focused destructive menu item's tint.
 */
const destructiveMenuTintClass = "bg-destructive/10 dark:bg-destructive/20";
const successTintClass = "bg-success/8 dark:bg-success/12";
const warningTintClass = "bg-warning/8 dark:bg-warning/12";
const infoTintClass = "bg-info/8 dark:bg-info/12";

/**
 * Each status token with a tint its text is drawn on, and the surfaces
 * under that tint.
 */
const tintPairs: [token: string, tintClasses: string, on: string[]][] = [
  ["destructive", destructiveTintClass, surfaces],
  ["destructive", destructiveHoverTintClass, surfaces],
  ["destructive", destructiveMenuTintClass, ["popover"]],
  ["success", successTintClass, surfaces],
  ["warning", warningTintClass, surfaces],
  ["info", infoTintClass, surfaces],
];

/**
 * Each token that draws a mark with meaning: a field's outline, the focus
 * ring, an account's colour.
 */
const markTokens = [
  "input",
  "ring",
  "account-1",
  "account-2",
  "account-3",
  "account-4",
  "account-5",
  "account-6",
  "account-7",
  "account-8",
];

/**
 * What a background computes to when its value is not a colour.
 */
const noColour = "rgba(0, 0, 0, 0)";

/**
 * themed returns an element inside the theme, to read computed colours
 * from. It stays in the page until the test ends.
 */
function themed(theme: string): HTMLElement {
  const root = document.createElement("div");
  root.className = theme;
  document.body.append(root);
  onTestFinished(() => root.remove());
  const element = root.appendChild(document.createElement("div"));

  // Each theme's block in `styles.css` sets its color-scheme, so a theme
  // whose class no longer applies is caught here rather than scored with
  // the other theme's tokens.
  const scheme = getComputedStyle(element).colorScheme;
  if (scheme !== theme) {
    throw new Error(`the ${theme} theme does not apply (color-scheme ${scheme})`);
  }

  return element;
}

/**
 * colourOf returns a token's colour as the element's theme computes it.
 */
function colourOf(element: HTMLElement, token: string): string {
  element.className = "";
  element.style.backgroundColor = `var(--${token})`;
  const colour = getComputedStyle(element).backgroundColor;

  // A token `styles.css` does not declare computes to no colour, which
  // would pass as black under a dark theme's text.
  if (colour === noColour) {
    throw new Error(`--${token} is not declared`);
  }

  return colour;
}

/**
 * tintOf returns the see-through colour a tint's classes paint in the
 * element's theme.
 */
function tintOf(element: HTMLElement, tintClasses: string): string {
  element.style.backgroundColor = "";
  element.className = tintClasses;
  const colour = getComputedStyle(element).backgroundColor;

  // A class that builds no CSS paints nothing, which would score the text
  // on the bare surface, the easier case.
  if (colour === noColour) {
    throw new Error(`${tintClasses} paints no colour`);
  }

  return colour;
}

describe.each(["light", "dark"])("the %s theme's tokens", (theme) => {
  it("keep text readable on every surface it is drawn on", () => {
    const element = themed(theme);

    const low = textPairs.flatMap(([token, on]) =>
      on
        .map((surface) => ({
          pair: `${token} on ${surface}`,
          ratio: contrast(colourOf(element, token), colourOf(element, surface)),
        }))
        .filter(({ ratio }) => ratio < textContrast),
    );

    expect(low).toEqual([]);
  });

  it("keep a status's text readable on its tint, over every surface", () => {
    const element = themed(theme);

    const low = tintPairs.flatMap(([token, tintClasses, on]) =>
      on
        .map((surface) => ({
          pair: `${token} on ${tintClasses} over ${surface}`,
          ratio: contrast(
            colourOf(element, token),
            colourOf(element, surface),
            tintOf(element, tintClasses),
          ),
        }))
        .filter(({ ratio }) => ratio < textContrast),
    );

    expect(low).toEqual([]);
  });

  it("keep a field's outline, the focus ring and the account colours visible on every surface", () => {
    const element = themed(theme);

    const low = markTokens.flatMap((token) =>
      surfaces
        .map((surface) => ({
          pair: `${token} on ${surface}`,
          ratio: contrast(colourOf(element, token), colourOf(element, surface)),
        }))
        .filter(({ ratio }) => ratio < markContrast),
    );

    expect(low).toEqual([]);
  });
});

/**
 * Motion is where a surface is at the first and at the last frame of its
 * animation.
 */
type Motion = { first: DOMRect; last: DOMRect };

/**
 * watchMotion returns a function that returns surface's next motion, as
 * it opens or closes, once it has begun.
 *
 * DESIGN: it holds the animation at each of the two frames, reads the
 * surface's box there, and ends it, so what it reads does not depend on
 * the machine's speed.
 */
function watchMotion(surface: Locator): () => Motion | undefined {
  let motion: Motion | undefined;
  const read = () => {
    const element = surface.query();
    if (!element || motion) return;
    // The surface's own animations, and those of what holds it: a dialog's
    // panel moves, not the dialog in it.
    const running = document
      .getAnimations()
      .filter(({ effect }) => effect instanceof KeyframeEffect && effect.target?.contains(element));
    // Something else began, e.g. a control's own.
    if (running.length === 0) return;
    for (const animation of running) {
      animation.pause();
      animation.currentTime = 0;
    }
    const first = element.getBoundingClientRect();
    // Just before the end: at the end itself, a closing surface's keyframes
    // no longer apply.
    for (const animation of running)
      animation.currentTime = Number(animation.effect?.getComputedTiming().endTime) - 0.01;
    motion = { first, last: element.getBoundingClientRect() };
    for (const animation of running) animation.finish();
  };
  document.addEventListener("animationstart", read);
  onTestFinished(() => document.removeEventListener("animationstart", read));
  return () => motion;
}

function NewLabel({ isOpen }: { isOpen: boolean }) {
  return (
    <Dialog isOpen={isOpen}>
      <DialogTitle>New label</DialogTitle>
    </Dialog>
  );
}

// DESIGN.md "Space, size, shape, motion": reduced motion turns movement
// into fades. The rule in styles.css does it for every surface that moves
// by animate-in or animate-out: a dialog grows as it opens and shrinks as
// it closes, and the compose window rises, so each shows another part of
// the rule.
describe("with reduced motion", () => {
  beforeEach(async () => {
    await cdp().send("Emulation.setEmulatedMedia", {
      features: [{ name: "prefers-reduced-motion", value: "reduce" }],
    });
  });
  afterEach(async () => {
    await cdp().send("Emulation.setEmulatedMedia", { features: [] });
  });

  it("a dialog opens in place", async () => {
    const motion = watchMotion(page.getByRole("dialog", { name: "New label" }));

    await render(<NewLabel isOpen />);

    await expect.poll(motion).toBeDefined();
    expect(motion()?.first.toJSON()).toEqual(motion()?.last.toJSON());
  });

  it("a dialog closes in place", async () => {
    const dialog = page.getByRole("dialog", { name: "New label" });
    const opening = watchMotion(dialog);
    const { rerender } = await render(<NewLabel isOpen />);
    await expect.poll(opening).toBeDefined();
    const motion = watchMotion(dialog);

    await rerender(<NewLabel isOpen={false} />);

    await expect.poll(motion).toBeDefined();
    expect(motion()?.first.toJSON()).toEqual(motion()?.last.toJSON());
  });

  it("the compose window opens in place", async () => {
    const motion = watchMotion(page.getByRole("region", { name: "New message" }));
    const api = mailApi([], [listedAccount(1, "ana@example.com")]);
    await render(<RouterProvider router={await appRouter("/mail/inbox", api.server)} />);

    await userEvent.click(page.getByRole("button", { name: "Compose" }));

    await expect.poll(motion).toBeDefined();
    expect(motion()?.first.toJSON()).toEqual(motion()?.last.toJSON());
  });
});
