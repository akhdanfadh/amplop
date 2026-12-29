import {
  differenceCiede2000,
  filterDeficiencyDeuter,
  filterDeficiencyProt,
  filterDeficiencyTrit,
  parse,
  type Color,
} from "culori";
import { RouterProvider } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, onTestFinished } from "vite-plus/test";
import { cdp, page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Dialog, DialogTitle } from "@/components/ui/dialog";
import { appRouter } from "@/test/app-router";
import { listedAccount, mailApi } from "@/test/mail-api";
import { contrast, markContrast, textContrast } from "@/test/contrast";
import { edgeFade } from "@/test/edge-fade";
import { boxOf } from "@/test/layout";
import { twoFrames } from "@/test/wait";
import styles from "./styles.css?inline";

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

/**
 * Each status token with a tint its text is drawn on; a tint is
 * see-through, over any surface.
 */
const tintPairs: [token: string, tint: string][] = [
  ["destructive", "destructive-tint"],
  ["destructive", "destructive-tint-hover"],
  ["success", "success-tint"],
  ["warning", "warning-tint"],
  ["info", "info-tint"],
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
  // On <html>, as the theme script in src/routes/__root.tsx does.
  const root = document.documentElement;
  const was = root.className;
  root.className = theme;
  const element = document.body.appendChild(document.createElement("div"));
  onTestFinished(() => {
    element.remove();
    root.className = was;
  });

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
 * drawnTint returns the colour a status's tint is drawn in by its class, as
 * a component takes it. The hovered tint's comes from its token: Button's
 * own test holds its class.
 */
function drawnTint(element: HTMLElement, tint: string): Color {
  element.style.backgroundColor = "";
  element.className = `bg-${tint}`;
  // It has no class of its own to read: only the hover: and focus: ones
  // that use it are built.
  const drawn =
    tint === "destructive-tint-hover"
      ? colourOf(element, tint)
      : getComputedStyle(element).backgroundColor;
  const colour = parse(drawn);
  if (!colour) throw new Error(`${tint} is no colour`);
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

    const low = tintPairs.flatMap(([token, tint]) =>
      surfaces
        .map((surface) => ({
          pair: `${token} on ${tint} over ${surface}`,
          ratio: contrast(
            colourOf(element, token),
            colourOf(element, surface),
            colourOf(element, tint),
          ),
        }))
        .filter(({ ratio }) => ratio < textContrast),
    );

    expect(low).toEqual([]);
  });

  // DESIGN.md "Colour": a status's text and icons stand on its own tint.
  it("make each tint of its status's colour, see-through", () => {
    // Given
    const element = themed(theme);

    // When: the same colour but for rounding differs by less than 1, as
    // CIEDE2000 measures it.
    const difference = differenceCiede2000();
    const wrong = tintPairs.flatMap(([token, tint]) => {
      const status = parse(colourOf(element, token));
      if (!status) throw new Error(`--${token} is no colour`);
      const drawn = drawnTint(element, tint);
      const strength = drawn.alpha ?? 1;
      const apart = difference({ ...drawn, alpha: 1 }, status);
      return strength > 0 && strength < 1 && apart < 1 ? [] : [{ tint, strength, apart }];
    });

    // Then
    expect(wrong).toEqual([]);
  });

  it("make a destructive tint stronger under the pointer", () => {
    // Given
    const element = themed(theme);

    // When
    const [rest, hovered] = ["destructive-tint", "destructive-tint-hover"].map(
      (tint) => drawnTint(element, tint).alpha,
    );

    // Then
    expect(hovered).toBeGreaterThan(rest ?? 1);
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

// The strengths are set once for each theme in styles.css, "How much of a
// status's colour its tint holds": a dark surface needs more of it to show.
it.each(tintPairs.map(([, tint]) => tint))("draws %s stronger in the dark theme", (tint) => {
  // Given, When: one theme after the other, since the page has one at a time.
  const [light, dark] = ["light", "dark"].map((theme) => drawnTint(themed(theme), tint).alpha);

  // Then
  expect(dark).toBeGreaterThan(light ?? 1);
});

/**
 * How a colour looks under the three kinds of colour blindness DESIGN.md
 * "Colour" names.
 */
const deficiencies = {
  protanopia: filterDeficiencyProt(1),
  deuteranopia: filterDeficiencyDeuter(1),
  tritanopia: filterDeficiencyTrit(1),
};

/**
 * The least difference two account colours keep, as CIEDE2000 measures it:
 * amplop's own choice.
 */
const leastDifference = 10;

// DESIGN.md "Colour": account colours 1 to 4 stay distinct under protanopia,
// deuteranopia, and tritanopia.
it.each(["light", "dark"])(
  "keeps account colours 1 to 4 apart under protanopia, deuteranopia, and tritanopia, %s",
  (theme) => {
    // Given
    const element = themed(theme);
    const difference = differenceCiede2000();

    // When
    const close = Object.entries(deficiencies).flatMap(([kind, seen]) => {
      const colours = [1, 2, 3, 4].map((n) => {
        const colour = parse(colourOf(element, `account-${n}`));
        if (!colour) throw new Error(`--account-${n} is no colour`);
        return seen(colour);
      });
      return colours.flatMap((colour, i) =>
        colours
          .slice(i + 1)
          .map((other, j) => ({
            pair: `${i + 1} and ${i + j + 2} under ${kind}`,
            apart: difference(colour, other),
          }))
          .filter(({ apart }) => apart < leastDifference),
      );
    });

    // Then
    expect(close).toEqual([]);
  },
);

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

it("edge-fade-y hides nothing in a browser without scroll-driven animations", async () => {
  // Given: a page whose stylesheet names a property no browser has, which
  // it skips as an older one skips animation-timeline.
  const frame = document.createElement("iframe");
  document.body.append(frame);
  onTestFinished(() => frame.remove());
  const inside = frame.contentDocument;
  if (!inside) throw new Error("the frame has no document");
  const style = inside.createElement("style");
  style.textContent = styles.replaceAll("animation-timeline", "unknown-timeline");
  inside.head.append(style);

  // When: a box that scrolls, at its start.
  const box = inside.createElement("div");
  box.className = "h-20 edge-fade-y overflow-y-auto";
  box.innerHTML = '<div style="height: 500px"></div>';
  inside.body.append(box);

  // Then
  expect(box.scrollHeight).toBeGreaterThan(box.clientHeight);
  expect(edgeFade(box)).toEqual({ top: 0, bottom: 0 });
});

it("edge-fade-y draws its mask by how far the box is scrolled", async () => {
  // Given
  await render(
    <div className="h-40 edge-fade-y overflow-y-auto" data-testid="box">
      <div className="h-dvh" />
    </div>,
  );
  const box = page.getByTestId("box").element();
  // edgeFade can't tell whether a mask uses what it reads.
  const maskAt = async (top: number) => {
    box.scrollTop = top;
    await twoFrames();
    return getComputedStyle(box).maskImage;
  };

  // When
  const end = box.scrollHeight - box.clientHeight;
  const drawn = [await maskAt(0), await maskAt(end / 2), await maskAt(end)];

  // Then: the top changes the mask as the box leaves its start, the bottom as
  // it reaches its end.
  expect(new Set(drawn).size).toBe(drawn.length);
});

it.each([
  { way: "down", from: 0, to: "Row 10", edge: "bottom" },
  { way: "up", from: 9999, to: "Row 5", edge: "top" },
] as const)("edge-fade-y leaves a row it scrolls $way to clear of its fades", async (row) => {
  // Given
  await render(
    <div className="h-40 edge-fade-y overflow-y-auto" data-testid="box">
      {Array.from({ length: 20 }, (_, i) => (
        <p key={i} className="h-10">{`Row ${i}`}</p>
      ))}
    </div>,
  );
  const box = page.getByTestId("box").element();
  box.scrollTop = row.from;
  const target = page.getByText(row.to, { exact: true }).element();

  // When
  target.scrollIntoView({ block: "nearest" });

  // Then
  await expect.poll(() => edgeFade(box)[row.edge]).toBeGreaterThan(0);
  expect(boxOf(target).top - boxOf(box).top).toBeGreaterThanOrEqual(edgeFade(box).top);
  expect(boxOf(box).bottom - boxOf(target).bottom).toBeGreaterThanOrEqual(edgeFade(box).bottom);
});
