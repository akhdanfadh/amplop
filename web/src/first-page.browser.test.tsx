import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { openFirst, openFirstSignedOut } from "@/test/first-page";
import { ringAlways } from "@/test/focus-ring";
import { conversation } from "@/test/mail-api";
import { holdReads, problem } from "@/test/server";
import { twoFrames } from "@/test/wait";

// A file of its own: no test here presses more than a modifier key, as on a
// page just loaded.

describe("the first page", () => {
  it.each(["/mail/inbox", "/settings/security"])(
    "starts the keyboard in %s, with no ring",
    async (address) => {
      // When
      await openFirst(address);

      // Then
      const box = page.getByRole("region", { name: / page$/ });
      await expect.element(box).toHaveFocus();
      expect(getComputedStyle(box.element()).outlineStyle).toBe("none");
    },
  );

  it("still has focus after the browser's window lost it", async () => {
    // Given
    await openFirst("/mail/inbox");
    const box = page.getByRole("region", { name: "Mail page" });
    await expect.element(box).toHaveFocus();

    // When: the browser says so on the element, which stays the active one.
    box.element().dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
    await twoFrames();

    // Then
    await expect.element(box).toHaveFocus();
  });

  // These are how a member comes back to the tab, or part of a shortcut of the
  // browser's, not a move in the page.
  it.each(["Shift", "Control", "Alt", "Meta"])("starts with no ring after %s", async (key) => {
    // Given
    await userEvent.keyboard(`{${key}}`);

    // When
    await openFirst("/settings/security");

    // Then
    const box = page.getByRole("region", { name: "Settings page" });
    await expect.element(box).toHaveFocus();
    expect(getComputedStyle(box.element()).outlineStyle).toBe("none");
  });

  it("starts with no ring when it loaded long enough to show Loading...", async () => {
    // Given: as Back after a reload.
    const { router } = await openFirst("/settings/connected-accounts");
    await router.navigate({ to: "/mail/$place", params: { place: "inbox" } });
    await expect.element(page.getByRole("region", { name: "Mail page" })).toHaveFocus();
    router.update({ ...router.options, defaultPendingMs: 0 });
    void router.options.context.queryClient.invalidateQueries();

    // When
    router.history.back();

    // Then
    await expect.element(page.getByText("Loading...")).toBeVisible();
    const box = page.getByRole("region", { name: "Settings page" });
    await expect.element(box).toHaveFocus();
    expect(getComputedStyle(box.element()).outlineStyle).toBe("none");
  });

  it("has focus with no ring while the page after it loads, its pressed control gone", async () => {
    // Given
    const { router, server } = await openFirst("/settings/security");
    const signOut = page.getByRole("button", { name: "Sign out of this browser" });
    await expect.element(signOut).toBeVisible();
    router.update({ ...router.options, defaultPendingMs: 0 });
    const accounts = holdReads(server, "/api/v0/connected-accounts");
    void router.options.context.queryClient.invalidateQueries();
    signOut.element().focus();

    // When
    void router.navigate({ to: "/settings/connected-accounts" });

    // Then
    await expect.element(page.getByText("Loading...")).toBeVisible();
    const box = page.getByRole("region", { name: "Settings page" });
    await expect.element(box).toHaveFocus();
    expect(getComputedStyle(box.element()).outlineStyle).toBe("none");
    accounts.resolve();
  });

  // Both pages are in one frame, whose box has focus from the first on.
  it("starts at the title of an error after a page that opened well", async () => {
    // Given
    const { router, server } = await openFirst("/settings/security");
    const box = page.getByRole("region", { name: "Settings page" });
    await expect.element(box).toHaveFocus();
    server.on("GET", "/api/v0/connected-accounts", () =>
      problem(500, "/api/v0/problems/internal-error"),
    );
    void router.options.context.queryClient.invalidateQueries();

    // When
    await router.navigate({ to: "/settings/connected-accounts" });

    // Then
    const title = page.getByRole("heading", { level: 1, name: "Couldn't load this page" });
    await expect.element(title).toHaveFocus();
    expect(getComputedStyle(title.element()).outlineStyle).toBe("none");
  });

  it.each([
    ["the sign-in", () => openFirstSignedOut("/sign-in"), 1],
    ["an open conversation's", () => openFirst(`/mail/inbox/${conversation(1).id}`), 2],
  ])("starts at %s title with no ring", async (_, open, level) => {
    // When
    await open();

    // Then
    const title = page.getByRole("heading", { level });
    await expect.element(title).toHaveFocus();
    expect(getComputedStyle(title.element()).outlineStyle).toBe("none");
  });

  it.each([
    ["/mail/inbox", openFirst],
    ["/sign-in", openFirstSignedOut],
  ])("leaves %s to a browser that would draw a ring all the same", async (address, open) => {
    // Given
    ringAlways();

    // When
    await open(address);

    // Then
    await expect
      .element(page.getByRole("heading", { level: 1 }).or(page.getByRole("grid")).first())
      .toBeVisible();
    expect(document.activeElement).toBe(document.body);
  });

  it.each([
    ["that had started there", () => {}],
    ["left to the browser", ringAlways],
  ])("takes focus at its home as the window its address opened closes, %s", async (_, browser) => {
    // Given
    browser();
    await openFirst("/compose");
    const window = page.getByRole("region", { name: "New message" });
    await expect.poll(() => window.query()?.contains(document.activeElement)).toBe(true);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();

    // When: with no press, as every test here.
    const close = window.getByRole("button", { name: "Close" });
    close.element().dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 0 }));

    // Then
    await expect.element(window).not.toBeInTheDocument();
    await expect.element(row).toHaveFocus();
  });
});
