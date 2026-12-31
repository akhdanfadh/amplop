import {
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type PointerEvent,
  type ReactElement,
  type ReactNode,
} from "react";
import { cn } from "@/lib/cn";

/**
 * How long a dialog takes no press once it shows, amplop's own choice, in
 * milliseconds: nobody has read its question before.
 */
export const unseenMs = 500;

/**
 * HoldUntilSeen holds children, all of a dialog's content, until the dialog has
 * shown for unseenMs, so a press aimed at what it came up over, e.g. an
 * impatient second one on a slow phone, answers nothing. dropQuickRepeats alone
 * would let through a second press that lands farther off or comes later. Until
 * then:
 *
 * - no press by pointer acts, and none moves focus but one on a text field, so
 *   what is typed next still lands where focus is;
 * - no form is sent, by whatever means, e.g. a second Enter in a field that the
 *   browser filled by itself.
 *
 * The rest of the keyboard acts at once: typing, Escape, and Enter on a button
 * that sends no form, e.g. Cancel.
 *
 * DESIGN: by CSS first, not only by ignoring the press, so a browser test's
 * click waits for the button by itself. Only on the buttons: a press that falls
 * through all of the content would not reach the field it was aimed at. One
 * opened again while it still closes is not held anew, its question having been
 * read, unless its caller gives it another key.
 *
 * NOTE: after a page was too busy to answer, Chromium can run the timer below
 * before it hands over a press made earlier, so a press by pointer and an Enter
 * are judged by the time they were made, not by when the page hears them.
 *
 * NOTE: in Safari on an iPhone a press can count sooner than unseenMs after the
 * dialog shows, probably since the frame this counts from reaches the screen
 * late. A quick second tap there can also take focus from the field, and does
 * so without this hold too; cancelling the end of that touch did not change it.
 * Both seen on a simulated iPhone, iOS 27.3.
 */
export function HoldUntilSeen({ children }: { children: ReactNode }): ReactElement {
  const [held, setHeld] = useState(true);
  // The time, by the page's clock, from which a press counts.
  const takesFrom = useRef(Infinity);
  // Whether the last press by pointer was made before then, until its click.
  const early = useRef(false);
  const isEarly = (event: { timeStamp: number }) => event.timeStamp < takesFrom.current;

  useEffect(() => {
    // From the frame that draws it: a busy page can have the dialog long
    // before it shows it. Nothing to stop when the dialog closes sooner: React
    // ignores a state set after that
    // (https://github.com/reactwg/react-18/discussions/82).
    requestAnimationFrame(() =>
      setTimeout(() => {
        takesFrom.current = performance.now();
        setHeld(false);
      }, unseenMs),
    );
  }, []);

  useEffect(() => {
    const stopped = new AbortController();
    // On the document, since a press beside the content, e.g. on the dialog's
    // edge, takes focus too.
    document.addEventListener(
      "mousedown",
      (event) => {
        if (event.timeStamp < takesFrom.current && !isField(event.target)) event.preventDefault();
      },
      { capture: true, signal: stopped.signal },
    );
    return () => stopped.abort();
  }, []);

  function onPointerDown(event: PointerEvent): void {
    early.current = isEarly(event);
    // React Aria presses nothing that it did not hear go down.
    if (early.current) event.stopPropagation();
  }

  // The browser itself sends a form at the click, whatever became of the press.
  // Only the default is stopped: dropQuickRepeats must still hear the click.
  function onClick(event: MouseEvent): void {
    // A key's click, whose detail is 0, has no press by pointer.
    if (!early.current || event.detail === 0) return;
    early.current = false;
    event.preventDefault();
  }

  // The browser sends a form as Enter goes down, in a field or on the form's
  // own button. Form drops the repeats of a key held down since before.
  // NOTE: Cancel still acts, since React Aria presses it itself, also when the
  // default is stopped. That is from its source (usePress), not in its docs.
  function onKeyDown(event: KeyboardEvent): void {
    if (event.key === "Enter" && isEarly(event)) event.preventDefault();
  }

  return (
    <div
      className={cn("contents", held && "[&_button]:pointer-events-none")}
      onPointerDownCapture={onPointerDown}
      onClickCapture={onClick}
      onKeyDownCapture={onKeyDown}
      onSubmitCapture={(event) => {
        if (!isEarly(event)) return;
        event.preventDefault();
        event.stopPropagation();
      }}
    >
      {children}
    </div>
  );
}

/**
 * isField reports whether target is a field to type in.
 */
function isField(target: EventTarget | null): boolean {
  return target instanceof HTMLInputElement;
}
