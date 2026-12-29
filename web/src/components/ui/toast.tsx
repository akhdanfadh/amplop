import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
} from "react";
import { useFocusVisible } from "react-aria/useFocusVisible";
import {
  Disclosure,
  DisclosurePanel,
  Link,
  type LinkProps,
  type QueuedToast,
  Text,
  UNSTABLE_Toast as ToastPrimitive,
  UNSTABLE_ToastContent as ToastContentPrimitive,
  UNSTABLE_ToastQueue as ToastQueue,
  UNSTABLE_ToastRegion as ToastRegionPrimitive,
} from "react-aria-components";
import { CatchBoundary } from "@tanstack/react-router";
import { ChevronRightIcon, CircleAlertIcon, XIcon } from "lucide-react";
import { onAccountDataClear } from "@/api/account-data";
import { KeptPlace } from "@/components/kept-place";
import { Button, WaitingBox, buttonVariants } from "@/components/ui/button";
import { Tooltip, TooltipTrigger } from "@/components/ui/tooltip";
import { useScrolls } from "@/hooks/use-scrolls";
import { useTabHidden } from "@/hooks/use-tab-hidden";
import { cn } from "@/lib/cn";
import { useFocusHome } from "@/lib/focus-home";

// NOTE: React Aria's toast is still alpha, hence UNSTABLE_; its API may
// change in any upgrade, so recheck this file and its tests after one.

/**
 * ToastDetail is one group of a toast's details: its heading, e.g. why,
 * which one group alone may go without; and the items it holds, e.g. the
 * conversations refused for that reason, on one line each: text, e.g. a
 * subject, cut where it runs long, and note after it, e.g. its account, cut
 * only past two thirds of the line, so a long one leaves the text room. In a
 * toast too narrow for both, e.g. with large text, note stands under text,
 * which then takes up to three lines.
 */
export type ToastDetail = {
  heading?: string;
  items: readonly { key: string; text: string; note?: string }[];
};

/**
 * ToastAction is one step a toast offers: its name; what it does, onPress,
 * or the page it opens, href, written with linkOptions so a missing param
 * fails the types; and tip, its tooltip, e.g. the shortcut that does the
 * same. Taking it closes the toast, also when what it starts then asks the
 * member something, unless it stays: the caller then closes the toast. While
 * a promise onPress returned is open, the button waits, keeps focus, and says
 * working, e.g. "Trying again..."; the promise must not reject, since the
 * toast is where a failure is said. An action's Undo still has its own bar,
 * UndoBar (https://github.com/akhdanfadh/amplop/issues/51 makes it a toast).
 *
 * DESIGN: void | undefined, not void: a function that returns a promise fits
 * void alone, so a step that waits could lack the words it waits with. Such a
 * step stays, since nobody would see it wait in a toast that closed.
 */
export type ToastAction = { name: string; tip?: string; stays?: boolean } & (
  | { onPress: () => void | undefined; working?: never; href?: never }
  | { onPress: () => Promise<void>; working: string; stays: true; href?: never }
  | { href: NonNullable<LinkProps["href"]>; onPress?: never; working?: never }
);

/**
 * Shown is one toast in the queue: draw, what it shows; onClose, what runs
 * once it has gone; and, for an error, its words, which showError finds a
 * copy by, and what it is about, e.g. a label on a conversation, which
 * closeAbout closes it by.
 */
type Shown = {
  draw: (close: () => void) => ReactNode;
  onClose?: () => void;
  error?: { title: string; description?: string; about?: string[] };
};

/**
 * The app's one queue. React Aria shows the newest toast first.
 * No limit, so every toast shows at once: an error toast stays until
 * closed, and a limit would hide later ones; and a toast it hides would
 * count as gone (runOnCloses).
 */
const queue = new ToastQueue<Shown>();

/**
 * The toasts that were showing when the queue last changed.
 */
let showing = queue.visibleToasts;

/**
 * runOnCloses runs the onClose of each toast that has gone since the queue
 * last changed. One may show or close toasts itself, which runs this again:
 * showing is up to date before the first runs, so each runs once.
 *
 * DESIGN: not React Aria's own onClose, which runs while the toast is still
 * in the queue (from its source, not documented): one that closed its toast
 * again would run without end, and one that threw would leave it there.
 */
function runOnCloses(): void {
  const before = showing;
  showing = queue.visibleToasts;
  const kept = new Set(showing.map(({ key }) => key));
  for (const { key, content } of before) {
    if (kept.has(key)) continue;
    try {
      content.onClose?.();
    } catch (error) {
      // Thrown on, it would stop what closed the toast: at sign-out, the
      // clearing of the member's data (onAccountDataClear).
      reportError(error);
    }
  }
}

// The module lives as long as the page, so it never stops listening.
void queue.subscribe(runOnCloses);

/**
 * showNotice shows a toast and returns what closes it. notice returns a
 * ToastBody, or a component of the caller's that returns one, which may
 * read live data: the toast changes where it stands. onClose runs once, as
 * soon as the toast has left the queue, however it went, e.g. to empty the
 * list it showed; the page still draws it then. It may show and close
 * toasts, and one that throws is reported and stops nothing.
 */
export function showNotice(
  notice: (close: () => void) => ReactNode,
  { onClose }: { onClose?: () => void } = {},
): () => void {
  // No timeout of React Aria's: it cannot start once a toast shows, e.g.
  // when a send finishes. ToastBody counts the time.
  const key = queue.add({ draw: notice, onClose });
  return () => queue.close(key);
}

/**
 * The icon of a toast that says something failed.
 */
export const errorIcon = <CircleAlertIcon className="size-4 text-destructive" />;

/**
 * showError shows title, what failed, and description, the fix, with
 * details, which Details opens, and about, what closeAbout closes it
 * by. It stays until the member closes it. An error already showing is not
 * shown again: the one showing is then about both.
 */
export function showError(
  title: string,
  description?: string,
  { details, about }: { details?: readonly ToastDetail[]; about?: readonly string[] } = {},
): void {
  // With no limit, a failure repeated, e.g. every action while offline,
  // would stack copies the member must close one by one. The copy shown
  // takes on what the new one is about too, so closeAbout closes it only
  // once a newer action changed all of it.
  const shown = queue.visibleToasts.find(
    ({ content }) => content.error?.title === title && content.error.description === description,
  )?.content.error;
  if (shown) {
    if (shown.about && about) shown.about = [...new Set([...shown.about, ...about])];
    return;
  }
  queue.add({
    // No closesAfter, so the fix can't vanish before it is read.
    draw: () => (
      <ToastBody icon={errorIcon} title={title} description={description} details={details} />
    ),
    error: { title, description, about: about && [...about] },
  });
}

/**
 * closeAbout marks keys as no longer failing, e.g. what a newer action
 * changed again: each toast about them is then about the rest only, and
 * closes once nothing it was about is left. Keys match exactly; which keys
 * a change covers is the caller's to say.
 */
export function closeAbout(keys: Iterable<string>): void {
  const closed = new Set(keys);
  for (const toast of queue.visibleToasts) {
    const { error } = toast.content;
    if (!error?.about || error.about.length === 0) continue;
    const left = error.about.filter((key) => !closed.has(key));
    if (left.length === 0) queue.close(toast.key);
    else error.about = left;
  }
}

/**
 * shownAbout returns the keys the toasts still showing are about, so a
 * caller that tracks them can let go of the rest, e.g. one the member
 * closed.
 */
export function shownAbout(): Set<string> {
  return new Set(queue.visibleToasts.flatMap((toast) => toast.content.error?.about ?? []));
}

/**
 * closeToasts closes every toast, e.g. on sign-out, when no toast should
 * outlive the member it was for.
 */
export function closeToasts(): void {
  queue.clear();
  // Again, for a toast an onClose showed as its own went. That one's own
  // onClose does not run: one that always shows another would never end.
  showing = [];
  queue.clear();
}

// A toast is about one member's data: it ends with it.
// The module lives as long as the page, so it never stops listening.
void onAccountDataClear(closeToasts);

/**
 * What closes the toast around a ToastBody.
 */
const CloseContext = createContext<() => void>(() => undefined);

/**
 * Whether focus came by the keyboard or a screen reader, as Toaster last
 * heard.
 */
let byKeyboard = false;

/**
 * Toaster is the region every toast appears in, in the window's bottom
 * right corner, as wide as a narrow window leaves, above any open dialog or
 * drawer, above a minimised compose window (--toast-lift, styles.css), and
 * above the Undo bar while it shows (--undo-space, which UndoBar sets).
 * The newest is on top, so one that arrives moves none already there;
 * toasts that do not fit under the window's top scroll. The page under them
 * never changes. While the keyboard is on something they would hide, they
 * step aside (stepAside). F6 moves focus into the region and back. Render
 * it once, in the root.
 *
 * DESIGN: amplop's own, on React Aria's Toast: shadcn's React Aria flavour
 * offers only sonner, whose toast goes on counting its time while the
 * keyboard is on it, and whose script adds a `<style>` the
 * Content-Security-Policy blocks, an error in the console even with its
 * stylesheet imported.
 */
export function Toaster(): ReactElement {
  // By the keyboard or a screen reader, not :focus-visible, which a text
  // field matches after a tap too.
  const { isFocusVisible } = useFocusVisible();
  useEffect(() => {
    byKeyboard = isFocusVisible;
  }, [isFocusVisible]);
  const base = useRef<HTMLSpanElement>(null);
  // React Aria draws the region only while a toast shows.
  const region = useCallback((toasts: HTMLElement | null) => {
    if (!toasts) return undefined;
    const placeToasts = () => place(toasts);
    // A toast that comes, goes, or grows changes what they hide.
    const resized = new ResizeObserver(placeToasts);
    resized.observe(toasts);
    // So does what they stand on, which moves them but not their size.
    if (base.current) resized.observe(base.current);
    document.addEventListener("focusin", placeToasts);
    // Focus that goes into a frame, e.g. an HTML message's body, by a click
    // or by the keyboard, tells this page only that its window lost it.
    // A click into a frame less tall than the toasts and under them leaves
    // them at the top: it does not tell this page that the mouse took over.
    window.addEventListener("blur", placeToasts);
    // A press that moves no focus, e.g. on blank page, takes over from the
    // keyboard too. One on a toast must not move it from under the pointer.
    const onPress = (event: PointerEvent) => {
      if (!(event.target instanceof Node && toasts.contains(event.target))) placeToasts();
    };
    document.addEventListener("pointerup", onPress);
    holdUnderPointer(toasts);
    return () => {
      resized.disconnect();
      document.removeEventListener("focusin", placeToasts);
      window.removeEventListener("blur", placeToasts);
      document.removeEventListener("pointerup", onPress);
    };
  }, []);
  return (
    <>
      {/* As high as what the toasts stand on, and empty, so unseen. */}
      <span
        ref={base}
        className="fixed bottom-0 h-[calc(var(--undo-space,0px)+var(--toast-lift,0px))]"
      />
      {/* z-60, above a dialog's or drawer's scrim (z-50), so a toast shown
          before one opened stays in reach. Its 16 px of padding keep the
          toasts off the window's edges and hold their shadow, which a
          scrolling box would cut; a press there, or between two toasts, is
          the page's (pointer-events-none). Not while the toasts are as high
          as they may be (data-full): in Safari on an iPhone a finger scrolls
          only what takes presses. It would move the page in place of the
          toasts, or pull it down to reload, which loses them all.
          Off the page with the only toast in it (ToastBody's hidden): a
          screen reader would still find an empty "1 notification".
          scroll-p-7, those 16 px and the card's 12 px of py-3 (Card): what
          scrolls into view is a toast's words, and its edge comes too. */}
      <ToastRegionPrimitive
        ref={region}
        queue={queue}
        // Beside the page, which stays in use (useFocusHome).
        data-layer=""
        className="group/toasts pointer-events-none fixed right-0 bottom-[calc(var(--undo-space,0px)+var(--toast-lift,0px))] z-60 flex max-h-[min(var(--toast-room,100dvh),calc(100dvh-var(--undo-space,0px)-var(--toast-lift,0px)))] w-full max-w-104 scroll-p-7 flex-col gap-2 overflow-y-auto overscroll-contain rounded-xl p-4 outline-none has-[li:only-child_[data-off-page]]:hidden data-aside:top-0 data-aside:bottom-auto data-focus-visible:focus-ring-inset data-full:pointer-events-auto"
      >
        {({ toast }) => <Card toast={toast} />}
      </ToastRegionPrimitive>
    </>
  );
}

/**
 * place puts toasts where they hide nothing the keyboard is on, and gives
 * them the height they may take there.
 */
function place(toasts: HTMLElement): void {
  const { scrollTop } = toasts;
  stepAside(toasts);
  markFull(toasts);
  // stepAside measures the toasts at their whole height, where nothing
  // scrolls: that takes them back to their top.
  toasts.scrollTop = scrollTop;
}

/**
 * stepAside keeps toasts off the control the keyboard's focus is on, where
 * they would hide it: they then stand at the window's top (data-aside), or
 * stay at the bottom where there is more room below the control, and grow no
 * higher than that room (--toast-room). Otherwise they stand at the bottom.
 * Focus inside the toasts moves nothing.
 *
 * DESIGN: WCAG 2.2, 2.4.11 (AA), asks that a control the keyboard reaches is
 * not wholly hidden. One taller than the toasts, e.g. a message's text field,
 * cannot be, and one that fills half the window leaves them no room. A mouse
 * or a finger can close a toast.
 */
function stepAside(toasts: HTMLElement): void {
  const at = document.activeElement;
  if (!at || toasts.contains(at)) return;
  // Back at the bottom, whole, to see what lies under them there: measured
  // where they stand now, they would flip between the two places as they
  // grow. Nothing is painted before this ends.
  toasts.removeAttribute("data-aside");
  toasts.style.removeProperty("--toast-room");
  if (!byKeyboard) return;
  const box = toasts.getBoundingClientRect();
  const control = at.getBoundingClientRect();
  const x = control.left + control.width / 2;
  const y = control.top + control.height / 2;
  if (
    control.height > Math.min(box.height, window.innerHeight / 2) ||
    x < box.left ||
    y < box.top ||
    // Below the window it counts: a list scrolls its row into view a moment
    // later.
    (y > box.bottom && y < window.innerHeight)
  )
    return;
  // Once the control is in view.
  const above = Math.min(control.top, window.innerHeight - control.height);
  const below = box.bottom - control.bottom;
  toasts.toggleAttribute("data-aside", above >= below);
  toasts.style.setProperty("--toast-room", `${Math.max(above, below)}px`);
}

/**
 * markFull marks toasts (data-full) while they are as high as they may be:
 * from then on they scroll.
 *
 * DESIGN: by their height, not by whether they scroll now. Only a new height
 * is told (ResizeObserver), and where they fill it to the pixel, one that
 * says more makes them scroll at the same height.
 */
function markFull(toasts: HTMLElement): void {
  const highest = Number.parseFloat(getComputedStyle(toasts).maxHeight);
  // Less than 1 px short: a browser rounds the two each its own way.
  toasts.toggleAttribute("data-full", toasts.getBoundingClientRect().height > highest - 1);
}

/**
 * reveal scrolls the toasts no further than brings element, a part of one
 * of them, into view; one taller than they are ends up filling them. What
 * the toasts stand on, if it comes later, e.g. a minimised compose window's
 * strip, can put it out of view again: they scroll.
 *
 * DESIGN: not scrollIntoView, with block "nearest", which does the same but
 * scrolls all that is around the toasts too: the view of a member who has
 * zoomed in would jump to them.
 */
function reveal(element: HTMLElement): void {
  const toasts = element.closest<HTMLElement>("[role=region]");
  if (!toasts) return;
  // First: what has just come or grown can leave the toasts less height,
  // which puts it out of view.
  place(toasts);
  const view = toasts.getBoundingClientRect();
  const box = element.getBoundingClientRect();
  const { scrollPaddingTop, scrollPaddingBottom } = getComputedStyle(toasts);
  // How far each edge is past the view's own, below 0 above it.
  const top = box.top - view.top - Number.parseFloat(scrollPaddingTop);
  const bottom = box.bottom - view.bottom + Number.parseFloat(scrollPaddingBottom);
  if (top < 0 && bottom < 0) toasts.scrollTop += Math.max(top, bottom);
  if (top > 0 && bottom > 0) toasts.scrollTop += Math.min(top, bottom);
}

/**
 * holdUnderPointer marks toasts (data-held), whose time then waits, while a
 * mouse that moved on them stays there. One that lies still as a toast comes
 * under it holds nothing: nobody pointed at it.
 */
function holdUnderPointer(toasts: HTMLElement): void {
  let at: { x: number; y: number } | undefined;
  // Both listeners go with the element, which React Aria draws anew.
  toasts.addEventListener("pointermove", (event) => {
    // A browser sends a move to a pointer that lies still as the page
    // changes under it: only another place is a real one.
    if (at && (at.x !== event.clientX || at.y !== event.clientY)) toasts.dataset.held = "";
    at = { x: event.clientX, y: event.clientY };
  });
  toasts.addEventListener("pointerleave", () => {
    at = undefined;
    delete toasts.dataset.held;
  });
}

/**
 * Drawn is what a notice draws, as a component of its own: Card's boundary
 * catches only what fails in a component inside it.
 */
function Drawn({ draw, close }: { draw: Shown["draw"]; close: () => void }): ReactNode {
  return draw(close);
}

/**
 * Nothing stands in for a toast whose own code failed, until it has gone.
 */
function Nothing(): null {
  return null;
}

/**
 * Card is one toast: the surface everything a notice draws sits on. One
 * that fails as it draws closes, and the page stays as it is, e.g. a
 * half-written message.
 */
function Card({ toast }: { toast: QueuedToast<Shown> }): ReactElement {
  const { key, content } = toast;
  const close = useCallback(() => queue.close(key), [key]);
  const card = useRef<HTMLDivElement>(null);
  // A step that goes hands focus to what its toast still offers: Details
  // first, where a second Enter opens no page, else the next step, else Close.
  useFocusHome(
    card,
    () =>
      card.current?.querySelector<HTMLElement>("[aria-expanded]") ??
      card.current?.querySelector<HTMLElement>("a, button") ??
      null,
  );
  return (
    <ToastPrimitive
      ref={card}
      toast={toast}
      // Its focus ring sits inside: outside, the next toast is too near.
      // Fades in, so one that arrives is seen (DESIGN.md "Motion"); the
      // duration is the fade's only: with no transition, the focus ring
      // shows at once.
      // overflow-clip cuts the countdown's line at the round corners;
      // hidden would also make the card a box code can scroll.
      // The icon and Close's X stand 16 px from the side and the top: py-3 is
      // 12 px of it, and ToastBody centres them on the title's line, 4 px down.
      className="pointer-events-auto relative shrink-0 animate-in overflow-clip rounded-xl bg-popover px-4 py-3 text-sm text-popover-foreground shadow-popover ring-1 ring-border transition-none duration-200 ease-standard fade-in-0 outline-none has-data-off-page:hidden data-focus-visible:focus-ring-inset dark:ring-foreground/20"
    >
      <CatchBoundary getResetKey={() => key} errorComponent={Nothing} onCatch={close}>
        <CloseContext value={close}>
          <Drawn draw={content.draw} close={close} />
        </CloseContext>
      </CatchBoundary>
    </ToastPrimitive>
  );
}

/**
 * ToastBody is what every toast shows, in one look: icon, for a status;
 * title, what happened, which names the toast; subject, what it happened
 * to, e.g. a conversation's, on one line, cut where it runs long;
 * description, a sentence, e.g. the fix, shown whole; actions, under the
 * words beside an icon, else beside the words where they fit; details,
 * which only a toast with an icon has, folded under Details; and Close, on
 * the title's line. closesAfter closes it after that many ms, a line
 * shrinking as they pass, and may arrive later, e.g. once a send has
 * finished; words that change keep the time that is left. The time waits
 * while the pointer, once it moved there, or the keyboard is on the toasts
 * and while the tab is hidden. news goes up as something joins what the
 * toast says, e.g. another failure: it then fades in again and comes into
 * view. hidden takes the toast off the page, for the pointer, the keyboard,
 * and a screen reader alike, while something it opened stands in its place,
 * e.g. its question; a closesAfter begins again as it comes back.
 */
export function ToastBody({
  icon,
  title,
  subject,
  description,
  actions,
  details,
  closesAfter,
  news,
  hidden,
}: {
  icon?: ReactNode;
  title: string;
  subject?: string;
  description?: string;
  actions?: readonly ToastAction[];
  details?: readonly ToastDetail[];
  closesAfter?: number;
  news?: number;
  hidden?: boolean;
}): ReactElement {
  const words = useRef<HTMLDivElement>(null);
  const first = useRef(news);
  useEffect(() => {
    // Where the toasts scroll, one that arrives or changes can be out of
    // sight.
    if (words.current) reveal(words.current);
    if (first.current === news) return;
    const card = words.current?.closest("[role=alertdialog]");
    // As it faded in when it came (Card), but not from nothing: its words
    // stay readable.
    card?.animate([{ opacity: 0.35 }, { opacity: 1 }], {
      duration: 200,
      easing: getComputedStyle(card).animationTimingFunction,
    });
  }, [news]);
  return (
    <>
      {closesAfter !== undefined && <TimeLeft ms={closesAfter} />}
      {/* data-off-page: the mark by which Card hides itself, and Toaster its
          region. The toast stays drawn, unseen: React Aria looks only once
          for what describes it (below). */}
      <div className="relative flex flex-col" data-off-page={hidden || undefined}>
        {icon && (
          // Centred on the title's line, 24 px high with its space: 4 px
          // down for its own 16 px.
          <span className="absolute top-1 left-0 flex">{icon}</span>
        )}
        {/* The actions and Details sit outside the words: those are the
            alert, read at once and whole, and stay as they are. */}
        <div
          className={cn(
            "flex",
            // pr: an action beside the words ends 20 px before the X, 14 px
            // on a touch screen, where Close's box starts.
            icon ? "flex-col" : "flex-wrap items-start gap-x-3 pr-9 pointer-coarse:pr-7.5",
          )}
        >
          {/* Beside an icon the words are one column, 44 px from both the
              card's edges; the title alone ends 2 px sooner, at Close's box
              on a touch screen. basis-44: they keep 176 px, or the actions
              go under them. */}
          <ToastContentPrimitive
            ref={words}
            className={cn(
              "flex min-w-0 flex-col gap-0.5 py-0.5",
              icon ? "px-7" : "flex-1 basis-44",
            )}
          >
            <Text slot="title" className={cn("font-semibold wrap-break-word", icon && "mr-0.5")}>
              {title}
            </Text>
            {/* NOTE: one element, always here: React Aria looks once, as the
                toast shows, for what describes it (useSlotId; from its
                source, not documented). */}
            <Text slot="description" className="flex min-w-0 flex-col gap-0.5 empty:hidden">
              {subject !== undefined && (
                // A subject's direction from its first letter, as the list's.
                <span dir="auto" className="truncate text-muted-foreground">
                  {subject}
                </span>
              )}
              {description !== undefined && <span className="wrap-break-word">{description}</span>}
            </Text>
          </ToastContentPrimitive>
          {(actions?.length || details) && (
            // One isolate box: keeps what a press hits beyond a button above
            // the words and under the next button.
            <div className="isolate flex flex-col">
              {actions && actions.length > 0 && (
                // -ml and ml: an action's text starts where the words do. The
                // actions stop at Close, as the title; two that do not fit
                // stand one under the other.
                <div className={cn("flex flex-wrap", icon ? "mr-7.5 ml-4.25" : "-ml-2.75")}>
                  {actions.map((action) => (
                    <Action key={action.name} action={action} />
                  ))}
                </div>
              )}
              {details && <Details details={details} />}
            </div>
          )}
        </div>
        {/* React Aria names it "Close", in the locale the root sets. Its X
            is centred on the title's line as the icon is: its box goes 4 px
            up for its 32 px, 10 px for a touch screen's 44; and as far from
            the side as from the top: 8 px and 14 px out. On a touch screen
            the box is 2 px from the card's edges, which would cut a focus
            ring outside it. */}
        <Button
          slot="close"
          variant="ghost"
          size="icon-sm"
          className="absolute -top-1 -right-2 pointer-coarse:-top-2.5 pointer-coarse:-right-3.5 pointer-coarse:data-focus-visible:focus-ring-inset"
        >
          <XIcon aria-hidden="true" />
        </Button>
      </div>
    </>
  );
}

/**
 * TimeLeft is a toast's countdown of ms, a line shrinking along its top,
 * which closes the toast as it ends.
 *
 * DESIGN: the line's animation is the toast's only clock, so what it shows
 * and when the toast closes cannot drift apart; paused, the animation
 * pauses too.
 */
function TimeLeft({ ms }: { ms: number }): ReactElement {
  const close = useContext(CloseContext);
  const hidden = useTabHidden();
  return (
    <span
      aria-hidden="true"
      // It runs on through a theme switch, which ends every other animation
      // at once (styles.css): a duration in style wins over that rule. With
      // reduced motion too: it is the countdown, not decoration.
      // What holds it is a mouse that moved there (holdUnderPointer) or
      // focus the keyboard gave: a click or a tap leaves focus on a toast
      // too, and would hold the time until the next one elsewhere.
      data-paused={hidden || undefined}
      className="absolute inset-x-0 top-0 h-0.5 origin-left animate-[drain_linear_forwards] bg-primary group-has-data-focus-visible/toasts:paused group-data-focus-visible/toasts:paused group-data-held/toasts:paused data-paused:paused"
      style={{ animationDuration: `${ms}ms` }}
      onAnimationEnd={close}
    />
  );
}

/**
 * A button under a toast's words, an action or Details: its text sits
 * 4 px below what is above it, the words or another action. Its box is low,
 * and before: carries what a press hits past it to 32 px, 44 px for a touch
 * screen (DESIGN.md "Control height"), under the boxes, so a press on an
 * action's words is always its own. Two actions that stack share the space
 * between them. The focus ring sits inside: outside, the card's edge cuts it
 * and it crosses the words above. A name wraps where large text leaves no
 * room.
 */
const lowButtonClass =
  "relative -my-0.5 min-h-7 shrink justify-start py-0.5 text-left before:absolute before:-inset-x-px before:-inset-y-0.75 before:-z-1 data-focus-visible:focus-ring-inset pointer-coarse:my-0 pointer-coarse:min-h-6 pointer-coarse:py-px pointer-coarse:before:-inset-y-2.75";

/**
 * Action is one of a toast's steps, a link where it opens a page, drawn
 * alike.
 */
function Action({ action }: { action: ToastAction }): ReactElement {
  const closeToast = useContext(CloseContext);
  const close = action.stays ? undefined : closeToast;
  const [waits, setWaits] = useState(false);
  let step =
    action.href !== undefined ? (
      <Link
        href={action.href}
        onPress={close}
        className={cn(
          buttonVariants({ variant: "ghost", size: "sm" }),
          lowButtonClass,
          "text-primary",
        )}
      >
        {action.name}
      </Link>
    ) : (
      <Button
        variant="ghost"
        size="sm"
        className={cn(lowButtonClass, "text-primary")}
        isPending={waits}
        working={action.working ?? null}
        onPress={() => {
          const done = action.onPress();
          if (done) {
            setWaits(true);
            void done.finally(() => setWaits(false));
          }
          close?.();
        }}
      >
        {action.name}
      </Button>
    );
  // The steps beside and below it stay where they are as it grows.
  if (action.working !== undefined)
    step = (
      <KeptPlace
        box={
          <WaitingBox
            variant="ghost"
            size="sm"
            className={lowButtonClass}
            working={action.working}
          />
        }
      >
        {step}
      </KeptPlace>
    );
  if (action.tip === undefined) return step;
  return (
    <TooltipTrigger>
      {step}
      <Tooltip>{action.tip}</Tooltip>
    </TooltipTrigger>
  );
}

/**
 * The words that open a toast's details.
 */
const detailsName = "Details";

/**
 * Details is a toast's details, folded under Details: each group's heading
 * over its items. Where they run long the list scrolls, not the toast, so
 * its words, its steps, and Close stay in view.
 */
function Details({ details }: { details: readonly ToastDetail[] }): ReactElement {
  const id = useId();
  const panel = useRef<HTMLDivElement>(null);
  const { ref: list, scrolls } = useScrolls();
  const [open, setOpen] = useState(false);
  useEffect(() => {
    // Under other toasts, an opened list can end below them.
    if (open && panel.current) reveal(panel.current);
  }, [open]);
  return (
    <Disclosure
      isExpanded={open}
      onExpandedChange={setOpen}
      className="group/details flex flex-col"
    >
      {/* ml-4: the chevron near where the words above start. Open, it keeps
          no fill: the turned chevron says it is open, and a fill reads as a
          stuck press. */}
      <Button
        slot="trigger"
        variant="ghost"
        size="sm"
        className={cn(lowButtonClass, "ml-4 self-start aria-expanded:not-hover:bg-transparent")}
      >
        <ChevronRightIcon
          aria-hidden="true"
          className="transition-transform duration-150 ease-standard group-data-expanded/details:rotate-90 motion-reduce:transition-none"
        />
        {detailsName}
      </Button>
      {/* From edge to edge of the card, under a hairline. The margins are
          there only while open: folded, the panel is hidden="until-found",
          which keeps them. It draws the list's focus ring, whose edges the
          list's own fade would hide. */}
      <DisclosurePanel
        ref={panel}
        className="@container -mx-4 rounded-b-xl border-border group-data-expanded/details:mt-2 group-data-expanded/details:-mb-3 group-data-expanded/details:border-t has-[[tabindex]:focus-visible]:focus-ring-inset"
      >
        {/* A quarter of the window, but 9rem at least: on a phone on its side
            a quarter is three lines. */}
        <div
          ref={list}
          // oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- Safari gives a scrolling box no Tab stop of its own, and the keyboard could not scroll it.
          tabIndex={0}
          className={cn(
            "flex max-h-[max(9rem,25dvh)] flex-col gap-2 overflow-y-auto px-11 pt-2 pb-3 outline-none @max-xs:gap-3",
            scrolls && "edge-fade-y",
          )}
        >
          {details.map((group, at) => (
            // oxlint-disable-next-line react/no-array-index-key -- two headings may be the same, e.g. of accounts with one name, and a group keeps no state.
            <div key={at} className="flex flex-col gap-0.5">
              {/* Body weight under the toast's 600 title, its items muted
                  under it (DESIGN.md "Type"). Heard once, as its list's
                  name. */}
              {group.heading !== undefined && (
                <p id={`${id}-${at}`} aria-hidden="true">
                  {group.heading}
                </p>
              )}
              <ul
                aria-labelledby={group.heading === undefined ? undefined : `${id}-${at}`}
                className="flex flex-col gap-1 text-muted-foreground @max-xs:gap-2"
              >
                {group.items.map((item) => (
                  <li key={item.key} className="flex gap-x-1 @max-xs:flex-col">
                    <span
                      dir="auto"
                      className="min-w-0 truncate @max-xs:line-clamp-3 @max-xs:wrap-anywhere @max-xs:whitespace-normal"
                    >
                      {item.text}
                    </span>
                    {item.note && (
                      <span className="max-w-2/3 shrink-0 truncate @max-xs:max-w-full">
                        <span className="@max-xs:hidden">· </span>
                        {item.note}
                      </span>
                    )}
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </div>
      </DisclosurePanel>
    </Disclosure>
  );
}
