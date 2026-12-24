import { expect, it } from "vite-plus/test";
import { render } from "vitest-browser-react";
import { connectedAccountsAccountsItemColorMax } from "@/api/generated/model/connectedAccounts.zod";
import { accountBorder, accountDot, accountRing } from "./account-mark";

it("draws each account colour the API can give as a dot, a border, and a ring", async () => {
  // Given
  const colors = Array.from(
    { length: connectedAccountsAccountsItemColorMax },
    (_, index) => index + 1,
  );

  // When
  const { container } = await render(
    colors.map((color) => (
      <i
        key={color}
        className={`${accountDot(color)} ${accountBorder(color)} ${accountRing(color)}`}
      />
    )),
  );

  // Then: a class Tailwind did not build leaves a colour that is not the
  // account's.
  const drawn = [...container.querySelectorAll("i")].map((mark) => [
    getComputedStyle(mark).backgroundColor,
    getComputedStyle(mark).borderTopColor,
    getComputedStyle(mark, "::after").borderTopColor,
  ]);
  expect(drawn.filter(([dot, border, ring]) => dot !== border || dot !== ring)).toEqual([]);
  expect(new Set(drawn.map(([dot]) => dot)).size).toBe(colors.length);
});
