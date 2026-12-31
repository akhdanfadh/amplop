import {
  createBrowserHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
  type AnyRouter,
} from "@tanstack/react-router";
import { useEffect, useState, type ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { presence } from "@/api/presence";
import { held } from "@/test/server";
import { LeaveWarning } from "./leave-warning";

// On the browser's own history, where Back moves the address before the router
// asks: a history in memory asks nothing on Back.

const text = {
  title: "Leave the form?",
  description: "It is not saved.",
  stay: "Stay",
  leave: "Leave",
  leaveVariant: "destructive",
} as const;

/**
 * What a save does to the form: "stays", which then holds no work, or "closes".
 */
type FormAfterSave = "stays" | "closes";

/**
 * Form holds unsent work until saved resolves; it then does what after says,
 * and onSaved runs, e.g. to leave.
 */
function Form({
  saved,
  after,
  onSaved,
}: {
  saved: Promise<void>;
  after: FormAfterSave;
  onSaved: () => void;
}): ReactElement {
  const [active, setActive] = useState(true);
  const [open, setOpen] = useState(true);
  useEffect(() => {
    void saved.then(() => {
      if (after === "stays") setActive(false);
      else setOpen(false);
      onSaved();
    });
    // oxlint-disable-next-line react/exhaustive-deps -- once: the test saves once.
  }, []);
  return (
    <>
      <h1>Form</h1>
      <p>{active && open ? "Not saved" : "Saved"}</p>
      <button type="button" onClick={() => setActive(true)}>
        Type
      </button>
      {open && <LeaveWarning active={active} text={text} signOutText={text} onSessionEnd="stay" />}
    </>
  );
}

/**
 * openForm opens the first page, the start page, and the form, asks the form's
 * question with Back, which moves the address to the start page, and returns
 * save, which saves the form's work, does what after says, and then runs onSaved,
 * and loadNext, which lets the page called next load.
 */
async function openForm(after: FormAfterSave, onSaved: (router: AnyRouter) => void = () => {}) {
  const saved = held();
  const loaded = held();
  const root = createRootRoute({ component: Outlet });
  const routes = [
    createRoute({ getParentRoute: () => root, path: "/first", component: () => <h1>First</h1> }),
    createRoute({ getParentRoute: () => root, path: "/start", component: () => <h1>Start</h1> }),
    createRoute({
      getParentRoute: () => root,
      path: "/form",
      component: () => <Form saved={saved.promise} after={after} onSaved={() => onSaved(router)} />,
    }),
    createRoute({
      getParentRoute: () => root,
      path: "/next",
      loader: () => loaded.promise,
      component: () => <h1>Next</h1>,
    }),
  ];
  const router: AnyRouter = createRouter({
    routeTree: root.addChildren(routes),
    history: createBrowserHistory(),
  });
  await render(<RouterProvider router={router} />);
  await expect.element(page.getByRole("heading", { name: "First" })).toBeVisible();
  await router.navigate({ href: "/start" });
  await router.navigate({ href: "/form" });
  await expect.element(page.getByText("Not saved")).toBeVisible();
  history.back();
  await expect.element(question()).toBeVisible();
  return { save: saved.resolve, loadNext: loaded.resolve };
}

const question = () => page.getByRole("alertdialog", { name: text.title });

const testAddress = location.pathname + location.search;
beforeEach(() => history.replaceState(null, "", "/first"));
afterEach(() => history.replaceState(null, "", testAddress));

describe("LeaveWarning whose question Back opened, once the work is saved", () => {
  it("closes it, and keeps the page and its address", async () => {
    // Given
    const { save } = await openForm("stays");

    // When
    save();

    // Then
    await expect.element(question()).not.toBeInTheDocument();
    await expect.poll(() => location.pathname).toBe("/form");
    await expect.element(page.getByRole("heading", { name: "Form" })).toBeVisible();
  });

  it("asks nothing again by itself once the page holds new work", async () => {
    // Given
    const { save } = await openForm("stays");
    save();
    await expect.element(question()).not.toBeInTheDocument();

    // When
    await userEvent.click(page.getByRole("button", { name: "Type" }));

    // Then
    await expect.element(page.getByText("Not saved")).toBeVisible();
    expect(question().query()).toBeNull();
  });

  it("puts the form's address back also when the form closes, so Back opens the page before it", async () => {
    // Given
    const { save } = await openForm("closes");
    save();
    await expect.element(question()).not.toBeInTheDocument();
    await expect.poll(() => location.pathname).toBe("/form");

    // When
    history.back();

    // Then
    await expect.element(page.getByRole("heading", { name: "Start" })).toBeVisible();
    expect(location.pathname).toBe("/start");
  });

  it.each(["stays", "closes"] as const)(
    "leaves the way to the next page alone, which takes the place Back moved to, as the form %s",
    async (after) => {
      // Given a save that leads on, in the form's place.
      const { save, loadNext } = await openForm(after, (own) => {
        void own.navigate({ href: "/next", replace: true, ignoreBlocker: true });
      });
      save();
      await expect.poll(() => location.pathname).toBe("/next");
      await expect.element(question()).not.toBeInTheDocument();
      loadNext();
      await expect.element(page.getByRole("heading", { name: "Next" })).toBeVisible();

      // When
      history.back();

      // Then one Back opens the page before that place.
      await expect.element(page.getByRole("heading", { name: "First" })).toBeVisible();
      expect(location.pathname).toBe("/first");
    },
  );

  // The page is only covered (presence.ts), and may show again.
  it.each(["asking", "unreached"] as const)(
    "puts the form's address back when the form closes while the tab is %s whose session it is",
    async (known) => {
      // Given
      const { save } = await openForm("closes");
      onTestFinished(() => presence.setState(() => "here"));
      presence.setState(() => known);

      // When
      save();

      // Then
      await expect.poll(() => location.pathname).toBe("/form");
    },
  );
});
