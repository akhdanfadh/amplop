import { useState, type ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { useStartTOTPEnrollment } from "@/api/generated/amplop";
import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { shownAfterMs } from "@/api/updating";
import { unseenMs } from "@/components/hold-until-seen";
import { androidBack } from "@/test/android-back";
import { fakeClock } from "@/test/clock";
import { holdClosing } from "@/test/hold-closing";
import { tap } from "@/test/press";
import { testQueryClient } from "@/test/query-client";
import { renderWithQueries } from "@/test/render-with-queries";
import {
  copyThatUpdates,
  data,
  fakeServer,
  held,
  lose,
  memberSession,
  problem,
  updatingDetail,
  type Server,
} from "@/test/server";
import { wrongPassword, wrongPasswordText } from "@/features/identity/test/helpers";
import { PasswordDialog } from "./dialog";

const created = 201;
const forbidden = 403;
const tooMany = 429;
const fault = 500;
const operation = "/api/v0/totp";
const typed = " pass word ";

const refused = () =>
  problem(forbidden, "/api/v0/problems/forbidden", { detail: "Only administrators can do this." });

const opener = (who = "Ann") => page.getByRole("button", { name: `Let ${who} in` });
const dialog = () => page.getByRole("dialog");
const field = () => dialog().getByLabelText("Your amplop password", { exact: true });
const confirm = () => dialog().getByRole("button", { name: "Open the door", exact: true });
const cancel = () => dialog().getByRole("button", { name: "Cancel", exact: true });
const closing = () => dialog().element().closest("[data-exiting]");

/**
 * Door is a page's use of PasswordDialog, on one of the operations that ask for
 * the password: it asks before it lets Ann or Bo in, and drops the question on
 * each of the dialog's three answers. text is the question's; with refusals
 * "to the page" it takes a refusal itself and says it.
 */
function Door({
  text,
  refusals = "in the dialog",
  onClosed,
}: {
  text?: string;
  refusals?: "in the dialog" | "to the page";
  onClosed?: () => void;
}): ReactElement {
  const [who, setWho] = useState<string>();
  const [said, setSaid] = useState("");
  const mutation = useStartTOTPEnrollment({ mutation: { gcTime: 0 } });
  const close = () => setWho(undefined);
  return (
    <>
      {["Ann", "Bo"].map((name) => (
        <button key={name} type="button" onClick={() => setWho(name)}>
          Let {name} in
        </button>
      ))}
      <p>{said}</p>
      <PasswordDialog
        question={
          who === undefined
            ? undefined
            : {
                title: <>Let {who} in?</>,
                label: `Let ${who} in?`,
                ...(text !== undefined && { text }),
                reason: "this opens the door",
                button: "Open the door",
                working: "Opening...",
                message: (err) => failureMessage(err, `${who} might be outside.`),
                variables: (currentPassword) => ({ data: { currentPassword } }),
                onDone: () => {
                  close();
                  setSaid(`${who} is in.`);
                },
                ...(refusals === "to the page" && {
                  onRefused: (err: ApiError) => {
                    close();
                    setSaid(`The page got a ${err.status}.`);
                  },
                }),
              }
        }
        email="ana@example.com"
        mutation={mutation}
        onClose={close}
        {...(onClosed && { onClosed })}
      />
    </>
  );
}

/**
 * show renders Door with props for a signed-in member of the returned server,
 * which takes any password.
 */
async function show(
  props: Parameters<typeof Door>[0] = {},
  client = testQueryClient(),
): Promise<Server> {
  const server = fakeServer(memberSession).install();
  server.on("POST", operation, () => data({ secret: "S", uri: "otpauth://totp/amplop" }, created));
  await renderWithQueries(<Door {...props} />, client);
  return server;
}

/**
 * send opens the dialog, types a password, and presses the dialog's button.
 */
async function send(): Promise<void> {
  await userEvent.click(opener());
  await userEvent.fill(field(), typed);
  await userEvent.click(confirm());
}

/**
 * openFilled opens the dialog and fills its field at once, as a browser with a
 * saved password does, and returns when that was, by the page's clock.
 */
async function openFilled(): Promise<number> {
  await userEvent.click(opener());
  await userEvent.fill(field(), typed);
  await expect.poll(() => document.querySelector("[data-entering]")).toBeNull();
  return performance.now();
}

/**
 * hearAsMadeAt has the page hear every press from now on as made at time, as
 * one that was too busy to hear it sooner does, until the test ends.
 */
function hearAsMadeAt(time: number): void {
  const stopped = new AbortController();
  for (const type of ["pointerdown", "mousedown", "pointerup", "click", "keydown"])
    window.addEventListener(
      type,
      (event) => Object.defineProperty(event, "timeStamp", { value: time }),
      { capture: true, signal: stopped.signal },
    );
  onTestFinished(() => stopped.abort());
}

/**
 * The ways a member sends the form.
 */
const ways = [
  { by: "Enter", send: () => userEvent.keyboard("{Enter}") },
  {
    by: "Enter on its button",
    send: async () => {
      focusOn(confirm().element());
      await userEvent.keyboard("{Enter}");
    },
  },
  { by: "a mouse", send: () => userEvent.click(confirm()) },
  { by: "a finger", send: () => tap(confirm().element()) },
];

/**
 * eventAt returns a pointer's event of type made at time.
 */
function eventAt(type: string, time: number, init: PointerEventInit = {}): Event {
  const event = new PointerEvent(type, {
    bubbles: true,
    cancelable: true,
    pointerId: 1,
    ...init,
  });
  return Object.defineProperty(event, "timeStamp", { value: time });
}

/**
 * focusOn gives element focus, as Tab would.
 */
function focusOn(element: Element): void {
  if (element instanceof HTMLElement) element.focus();
}

describe("PasswordDialog", () => {
  it("asks in its field, says why, and names the form and the dialog", async () => {
    // Given
    await show();

    // When
    await userEvent.click(opener());

    // Then
    await expect.element(page.getByRole("dialog", { name: "Let Ann in?" })).toBeVisible();
    await expect.element(dialog().getByRole("form", { name: "Let Ann in?" })).toBeVisible();
    await expect.element(field()).toHaveFocus();
    await expect
      .element(field())
      .toHaveAccessibleDescription(
        "Enter the password you sign in with, since this opens the door.",
      );
  });

  it("says above the field what the write does, where its caller does, and reads it with the field", async () => {
    // Given
    await show({ text: "Ann reads everything." });

    // When
    await userEvent.click(opener());

    // Then
    const text = dialog().getByText("Ann reads everything.");
    await expect.element(text).toBeVisible();
    await expect.element(field()).toBeBelow(text);
    await expect
      .element(field())
      .toHaveAccessibleDescription(
        "Ann reads everything. Enter the password you sign in with, since this opens the door.",
      );
  });

  it("sends the password as typed, once, and closes on the answer", async () => {
    // Given
    const server = await show();

    // When
    await send();

    // Then
    await expect.element(page.getByText("Ann is in.")).toBeVisible();
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(opener()).toHaveFocus();
    expect(server.requests.map(({ body }) => body)).toEqual([{ currentPassword: typed }]);
  });

  it("keeps a wrong password at its field, whoever takes the refusals", async () => {
    // Given
    const server = await show({ refusals: "to the page" });
    server.once("POST", operation, wrongPassword);

    // When
    await send();

    // Then
    await expect
      .element(field())
      .toHaveAccessibleDescription(
        `Enter the password you sign in with, since this opens the door. ${wrongPasswordText}`,
      );
    await expect.element(field()).toHaveFocus();
    await expect.element(field()).toHaveValue(typed);
    expect(page.getByText(/^The page got/).query()).toBeNull();
  });

  it.each([
    {
      failure: "too many wrong passwords",
      answer: () =>
        problem(tooMany, "/api/v0/problems/sign-in-throttled", {
          detail: "Too many failed attempts.",
          retryAfter: 600,
        }),
      said: /^Too many failed attempts\. Try again after /,
    },
    { failure: "a lost answer", answer: () => lose(), said: /Ann might be outside\.$/ },
    { failure: "a fault", answer: () => problem(fault), said: /Ann might be outside\.$/ },
  ])("stays and says why after $failure", async ({ answer, said }) => {
    // Given
    const server = await show({ refusals: "to the page" });
    server.once("POST", operation, answer);

    // When
    await send();

    // Then
    await expect.element(dialog().getByRole("alert")).toMatchTextContent(said);
  });

  it("sends the same password at another press after a failure it keeps", async () => {
    // Given
    const server = await show({ refusals: "to the page" });
    server.once("POST", operation, () => lose());
    await send();
    await expect.element(dialog().getByRole("alert")).toBeVisible();

    // When
    await userEvent.click(confirm());

    // Then
    await expect.element(page.getByText("Ann is in.")).toBeVisible();
    expect(server.requests.map(({ body }) => body)).toEqual([
      { currentPassword: typed },
      { currentPassword: typed },
    ]);
  });

  // The field is filled at once, as a browser with a saved password does.
  it.each([
    { by: "Enter", when: "just before", ms: unseenMs - 1, sends: 0 },
    { by: "Enter", when: "once", ms: unseenMs, sends: 1 },
    { by: "a press", when: "just before", ms: unseenMs - 1, sends: 0 },
    { by: "a press", when: "once", ms: unseenMs, sends: 1 },
    { by: "the browser itself", when: "just before", ms: unseenMs - 1, sends: 0 },
  ])("sends $sends times by $by $when it has shown for a moment", async ({ by, ms, sends }) => {
    // Given
    const clock = fakeClock();
    const server = await show();
    await userEvent.click(opener());
    await userEvent.fill(field(), typed);
    await expect.poll(() => document.querySelector("[data-entering]")).toBeNull();
    await clock.advance(ms);

    // When: a member's press, which waits for nothing.
    if (by === "Enter") await userEvent.keyboard("{Enter}");
    else if (by === "the browser itself") document.querySelector("form")?.requestSubmit();
    else await userEvent.click(confirm(), { force: true });

    // Then
    await clock.advance(0);
    expect(server.requests).toHaveLength(sends);
  });

  it.each(ways)(
    "sends nothing by $by made too soon, also when a busy page hears it late",
    async ({ send: sendIt }) => {
      // Given
      const clock = fakeClock();
      const server = await show();
      const made = await openFilled();
      await clock.advance(0);
      await clock.advance(unseenMs);
      hearAsMadeAt(made);

      // When
      await sendIt();

      // Then
      await clock.advance(0);
      expect(server.requests).toEqual([]);
    },
  );

  it("keeps focus in its field at a press on its button made too soon and heard late", async () => {
    // Given
    const clock = fakeClock();
    await show();
    const made = await openFilled();
    await clock.advance(0);
    await clock.advance(unseenMs);
    hearAsMadeAt(made);

    // When
    await userEvent.click(confirm());

    // Then
    await expect.element(field()).toHaveFocus();
  });

  // A screen reader's click can come with no press before it.
  it.each([
    { press: "got its click", ownClick: true, detail: 1 },
    { press: "got none", ownClick: false, detail: 0 },
  ])("takes a click with no press after an early one that $press", async ({ ownClick, detail }) => {
    // Given
    const clock = fakeClock();
    const server = await show();
    const made = await openFilled();
    await clock.advance(0);
    await clock.advance(unseenMs);
    const button = confirm().element();
    const now = performance.now();
    button.dispatchEvent(eventAt("pointerdown", made));
    if (ownClick) button.dispatchEvent(eventAt("click", now, { detail: 1 }));

    // When
    button.dispatchEvent(eventAt("click", now, { detail }));

    // Then
    await expect.poll(() => server.requests).toHaveLength(1);
  });

  it("moves focus to its field at a press on it, also at first", async () => {
    // Given
    fakeClock();
    await show();
    await openFilled();
    focusOn(cancel().element());

    // When
    await userEvent.click(field(), { force: true });

    // Then
    await expect.element(field()).toHaveFocus();
  });

  it.each([
    { place: "its field", press: () => userEvent.click(field(), { force: true }) },
    { place: "its button", press: () => userEvent.click(confirm(), { force: true }) },
    { place: "its title", press: () => userEvent.click(dialog().getByRole("heading")) },
    {
      place: "its edge",
      press: () => userEvent.click(dialog(), { position: { x: 3, y: 3 } }),
    },
  ])("takes what is typed after a press on $place at first", async ({ press }) => {
    // Given
    fakeClock();
    await show();
    await userEvent.click(opener());
    await expect.element(field()).toHaveFocus();
    await expect.poll(() => document.querySelector("[data-entering]")).toBeNull();

    // When
    await press();
    await userEvent.keyboard("secret");

    // Then
    await expect.element(field()).toHaveValue("secret");
  });

  it("closes at once by Enter on Cancel", async () => {
    // Given
    fakeClock();
    const server = await show();
    await openFilled();
    focusOn(cancel().element());

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(server.requests).toEqual([]);
  });

  it("sends nothing at first either when it opens for another while it fades", async () => {
    // Given a question that has been read, and fades.
    const clock = fakeClock();
    const server = await show();
    await userEvent.click(opener());
    await expect.element(field()).toHaveFocus();
    await clock.advance(0);
    await clock.advance(unseenMs);
    holdClosing();
    await userEvent.click(cancel());
    await expect.poll(closing).not.toBeNull();
    // By its own click(), since the fading dialog still covers it.
    const bo = page.getByRole("button", { name: "Let Bo in", includeHidden: true }).element();
    if (!(bo instanceof HTMLElement)) throw new Error("No button.");
    bo.click();
    await expect.element(page.getByRole("dialog", { name: "Let Bo in?" })).toBeVisible();
    await userEvent.fill(field(), typed);

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await clock.advance(0);
    expect(server.requests).toEqual([]);
  });

  it("stays and says so while amplop is updating", async () => {
    // Given
    const clock = fakeClock();
    await show({ refusals: "to the page" });
    const copy = copyThatUpdates();
    copy.state = "updating";

    await userEvent.click(opener());
    await userEvent.fill(field(), typed);
    // The question has been read.
    await clock.advance(0);
    await clock.advance(unseenMs);

    // When it has waited as long as a write does.
    await userEvent.click(confirm());
    await clock.advance(2 * shownAfterMs);

    // Then
    await expect.element(dialog().getByRole("alert")).toMatchTextContent(updatingDetail);
    await expect.element(field()).toHaveValue(typed);
  });

  it("hands its caller a refusal that no password mends", async () => {
    // Given
    const server = await show({ refusals: "to the page" });
    server.once("POST", operation, refused);

    // When
    await send();

    // Then
    await expect.element(page.getByText("The page got a 403.")).toBeVisible();
    await expect.element(dialog()).not.toBeInTheDocument();
  });

  it("says such a refusal itself where its caller takes none", async () => {
    // Given
    const server = await show();
    server.once("POST", operation, refused);

    // When
    await send();

    // Then
    await expect
      .element(dialog().getByRole("alert"))
      .toHaveTextContent("Only administrators can do this.");
  });

  it.each([
    { way: "Cancel", leave: () => userEvent.click(cancel()) },
    { way: "Escape", leave: () => userEvent.keyboard("{Escape}") },
    { way: "Android's Back", leave: (back: () => boolean) => back() },
  ])("closes on $way with nothing sent, and gives focus back", async ({ leave }) => {
    // Given
    const back = androidBack();
    const server = await show();
    await userEvent.click(opener());
    await userEvent.fill(field(), typed);

    // When
    await leave(back);

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(opener()).toHaveFocus();
    expect(server.requests).toEqual([]);
  });

  it("waits for the answer to what it sent, whatever is pressed", async () => {
    // Given
    const back = androidBack();
    const server = await show();
    const reply = held();
    server.once("POST", operation, async (_, earlier) => {
      await reply.promise;
      return earlier();
    });
    await send();
    await expect.element(dialog().getByRole("button", { name: "Opening..." })).toBeVisible();

    // When
    await userEvent.keyboard("{Escape}");
    // Back is heard a moment after an Escape.
    await expect.poll(back).toBe(true);

    // Then
    await expect.element(cancel()).toBeDisabled();
    expect(closing()).toBeNull();
    reply.resolve();
    await expect.element(page.getByText("Ann is in.")).toBeVisible();
  });

  it("keeps no password once it is cancelled after a wrong one", async () => {
    // Given
    const client = testQueryClient();
    const server = await show({}, client);
    server.once("POST", operation, wrongPassword);
    await send();
    await expect.element(field()).toHaveAttribute("aria-invalid", "true");

    // When
    await userEvent.click(cancel());

    // Then: nothing visible says that the sent password is gone from memory.
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.poll(() => client.getMutationCache().getAll()).toEqual([]);
  });

  it.each([
    { failure: "a fault", answer: () => problem(fault), said: /Ann might be outside\.$/ },
    { failure: "a wrong password", answer: wrongPassword, said: wrongPasswordText },
  ])(
    "asks anew, empty and without $failure, when it opens for another while it fades",
    async ({ answer, said }) => {
      // Given Ann's failure in a dialog that fades.
      const server = await show();
      server.once("POST", operation, answer);
      await send();
      await expect.element(dialog().getByText(said)).toBeVisible();
      const letGo = holdClosing();
      await userEvent.click(cancel());
      await expect.poll(closing).not.toBeNull();

      // When: by its own click(), since the fading dialog still covers it.
      const bo = page.getByRole("button", { name: "Let Bo in", includeHidden: true }).element();
      if (!(bo instanceof HTMLElement)) throw new Error("No button.");
      bo.click();

      // Then
      await expect.element(page.getByRole("dialog", { name: "Let Bo in?" })).toBeVisible();
      letGo();
      await expect.element(field()).toHaveValue("");
      await expect.element(field()).toHaveFocus();
      expect(dialog().getByText(said).query()).toBeNull();
    },
  );

  it("sends nothing when its button is pressed while it fades", async () => {
    // Given
    const server = await show();
    await userEvent.click(opener());
    await userEvent.fill(field(), typed);
    const letGo = holdClosing();
    await userEvent.click(cancel());
    await expect.poll(closing).not.toBeNull();

    // When: forced, since a click waits for a button that no longer moves.
    await userEvent.click(confirm(), { force: true });

    // Then
    letGo();
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(server.requests).toEqual([]);
  });

  it("doesn't show a refusal itself while it fades, once its caller says it", async () => {
    // Given
    const server = await show({ refusals: "to the page" });
    server.once("POST", operation, refused);
    const letGo = holdClosing();

    // When
    await send();

    // Then
    await expect.element(page.getByText("The page got a 403.")).toBeInTheDocument();
    await expect.poll(closing).not.toBeNull();
    expect(dialog().getByRole("alert").query()).toBeNull();
    letGo();
    await expect.element(dialog()).not.toBeInTheDocument();
  });

  it("tells its caller once it has left the page", async () => {
    // Given
    const onClosed = vi.fn<(left: boolean) => void>();
    await show({ onClosed: () => onClosed(dialog().query() === null) });
    await userEvent.click(opener());
    await expect.element(field()).toHaveFocus();
    expect(onClosed).not.toHaveBeenCalled();

    // When
    await userEvent.click(cancel());

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(onClosed.mock.calls).toEqual([[true]]);
  });
});
