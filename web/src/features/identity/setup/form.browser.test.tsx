import { RouterProvider } from "@tanstack/react-router";
import { expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { appRouter } from "@/test/app-router";
import { data, fakeServer } from "@/test/server";

// The tests of the setup form, which the app shows until the first
// administrator exists.

// A browser's own password manager pairs the new-password fields it finds,
// so only the administrator's password and its confirmation are those.
it("asks for the setup token as a code, apart from the new password", async () => {
  const server = fakeServer();
  server.on("GET", "/api/v0/setup", () => data({ status: "open" }));
  await render(<RouterProvider router={await appRouter("/setup", server)} />);

  const token = page.getByLabelText("Setup token", { exact: true });
  await expect.element(token).toHaveAttribute("autocomplete", "one-time-code");
  await expect
    .element(page.getByLabelText("Password", { exact: true }))
    .toHaveAttribute("autocomplete", "new-password");
});
