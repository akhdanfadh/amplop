import { userEvent } from "vite-plus/test/browser/context";

/**
 * pressTextAbove presses the last paragraph of the page before control.
 */
export async function pressTextAbove(control: Element): Promise<void> {
  const above = [...document.querySelectorAll("[data-slot=page] p")].filter(
    (text) => text.compareDocumentPosition(control) & Node.DOCUMENT_POSITION_FOLLOWING,
  );
  await userEvent.click(above.at(-1)!, { position: { x: 5, y: 5 } });
}
