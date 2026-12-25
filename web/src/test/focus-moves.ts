import { onTestFinished } from "vite-plus/test";

/**
 * focusMoves returns the elements that take focus from this call until the
 * running test ends, in order, growing as they do: none while focus stays
 * where it is.
 */
export function focusMoves(): readonly EventTarget[] {
  const moves: EventTarget[] = [];
  const note = (event: FocusEvent) => {
    if (event.target) moves.push(event.target);
  };
  document.addEventListener("focusin", note);
  onTestFinished(() => document.removeEventListener("focusin", note));
  return moves;
}
