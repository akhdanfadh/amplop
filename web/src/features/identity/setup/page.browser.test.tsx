import { RouterProvider } from "@tanstack/react-router";
import { expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { appRouter } from "@/test/app-router";
import { boxesOf } from "@/test/layout";
import { data, fakeServer, lose, type Server } from "@/test/server";
import { doubleTextSize } from "@/test/text-size";
import { fullSize, narrowestWidth, phoneSize } from "@/test/viewport";

const command = "openssl rand -base64 32.";
const option = "-base64";
const paragraph = () => page.getByText(/^Generate a token with/);

/**
 * open renders the app's setup page, on a server with no setup token yet, in a
 * window as wide as width, and returns the server.
 */
async function open(width: number): Promise<Server> {
  await page.viewport(width, phoneSize.height);
  const server = fakeServer();
  server.on("GET", "/api/v0/setup", () => data({ status: "unconfigured" }));
  await render(<RouterProvider router={await appRouter("/setup", server)} />);
  await expect.element(paragraph()).toBeVisible();
  return server;
}

/**
 * drawnBoxes returns the box of each character drawn of text, a part of the
 * paragraph: the command that makes a token, the full stop after it included,
 * or its option.
 */
function drawnBoxes(text: string): DOMRect[] {
  const words = paragraph().element();
  const start = words.textContent.indexOf(text);
  return boxesOf(words)
    .slice(start, start + text.length)
    .filter((box) => box.width > 0);
}

it.each([fullSize.width, phoneSize.width, narrowestWidth])(
  "keeps the token's command and its full stop on one line in a %i px window",
  async (width) => {
    // When
    await open(width);

    // Then
    const [first, ...rest] = drawnBoxes(command);
    expect(rest.length).toBeGreaterThan(0);
    for (const box of rest) expect(box).not.toBeBelow(first);
  },
);

// WCAG 2.2, 1.4.4: text at 200% loses nothing.
it.each([phoneSize.width, narrowestWidth])(
  "keeps the token's command inside its paragraph with large text in a %i px window",
  async (width) => {
    // Given
    doubleTextSize();

    // When
    await open(width);

    // Then
    const boxes = drawnBoxes(command);
    expect(boxes.length).toBeGreaterThan(0);
    for (const box of boxes) expect(box).toBeInside(paragraph());
  },
);

// "rand -" over "base64 32" would read as another command.
it("keeps the command's option whole with large text in the narrowest window", async () => {
  // Given
  doubleTextSize();

  // When
  await open(narrowestWidth);

  // Then
  const [first, ...rest] = drawnBoxes(option);
  expect(rest).toHaveLength(option.length - 1);
  for (const box of rest) expect(box).not.toBeBelow(first);
});

it("keeps the page and says so when a recheck of the setup fails", async () => {
  // Given
  const server = await open(fullSize.width);
  server.on("GET", "/api/v0/setup", () => lose());

  // When
  await userEvent.click(page.getByRole("button", { name: "Check setup status" }));

  // Then
  await expect
    .element(page.getByRole("alert"))
    .toHaveTextContent("Could not check setup status. Can't reach amplop. Try again.");
  await expect.element(paragraph()).toBeVisible();
});
