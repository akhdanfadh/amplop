import { cdp } from "vite-plus/test/browser/context";

/**
 * repeatEnter sends one repeat of an Enter the member is holding down, with
 * Control held too or not, to the element in focus.
 *
 * DESIGN: through the browser's own protocol, as userEvent lets a key go
 * before it presses it again
 * (https://chromedevtools.github.io/devtools-protocol/tot/Input/#method-dispatchKeyEvent).
 */
export async function repeatEnter(held: "Enter" | "Control+Enter" = "Enter"): Promise<void> {
  // The protocol's number for Control.
  const control = 2;
  await cdp().send("Input.dispatchKeyEvent", {
    type: "keyDown",
    key: "Enter",
    code: "Enter",
    // What the key types, which makes the browser submit the form.
    text: "\r",
    windowsVirtualKeyCode: 13,
    autoRepeat: true,
    modifiers: held === "Control+Enter" ? control : 0,
  });
}

/**
 * repeatEscape sends one repeat of an Escape the member is holding down to the
 * element in focus, through the browser's protocol as repeatEnter does.
 */
export async function repeatEscape(): Promise<void> {
  await cdp().send("Input.dispatchKeyEvent", {
    type: "rawKeyDown",
    key: "Escape",
    code: "Escape",
    windowsVirtualKeyCode: 27,
    autoRepeat: true,
  });
}
