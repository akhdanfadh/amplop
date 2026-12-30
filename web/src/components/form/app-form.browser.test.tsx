import { StrictMode } from "react";
// oxlint-disable-next-line no-restricted-imports -- the form kit wraps TanStack Form.
import { revalidateLogic } from "@tanstack/react-form";
// oxlint-disable-next-line no-restricted-imports -- the kit's test sends through a mutation of its own, as a generated hook would.
import { QueryClientProvider, useMutation } from "@tanstack/react-query";
import { boxesOf, boxOf, stripOf } from "@/test/layout";
import { testQueryClient } from "@/test/query-client";
import { doubleTextSize } from "@/test/text-size";
import * as z from "zod";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { CatchBoundary } from "@tanstack/react-router";
import type { ListedAccount } from "@/api/generated/model";
import { ApiError } from "@/api/transport";
import { emailAddress } from "@/api/validation";
import { RequestError } from "@/components/request-error";
import { listedAccount } from "@/test/mail-api";
import { fullSize, phoneSize } from "@/test/viewport";
import { useAppForm } from "./app-form";
import { useFormRequest } from "./request";
import { waitFor } from "@/test/wait";

const unprocessable = 422;
const fields = ["email", "password"] as const;
const Schema = z.object({
  email: emailAddress(z.string().max(254)),
  password: z.string().min(1, { error: "Enter your password." }),
});
type Values = z.infer<typeof Schema>;

/**
 * refusal returns the server's 422 refusing the email field with message.
 */
function refusal(message: string, location = "body.email"): ApiError {
  return new ApiError("http", {
    method: "POST",
    status: unprocessable,
    problem: { status: unprocessable, title: "Invalid input", errors: [{ location, message }] },
  });
}

/**
 * Send sends a form's values, as a request does.
 */
type Send = (value: Values) => Promise<void>;

/**
 * pending returns a request that waits until resolve or reject is called.
 */
function pending(): { promise: Promise<void>; resolve: () => void; reject: (err: Error) => void } {
  const settle: { done?: () => void; fail?: (err: Error) => void } = {};
  const promise = new Promise<void>((done, fail) => {
    settle.done = done;
    settle.fail = fail;
  });
  return { promise, resolve: () => settle.done?.(), reject: (err) => settle.fail?.(err) };
}

/**
 * broken fails as a fault in the form's own code, not a request.
 */
function broken(): Promise<void> {
  return Promise.reject(new Error("A bug in the form."));
}

/**
 * refusingSecret fails as a refusal of an input the form does not render.
 */
function refusingSecret(): Promise<void> {
  return Promise.reject(refusal("Enter a valid value.", "body.secret"));
}

/**
 * TestForm sends its values with send through a mutation, as a form built
 * on the shared fields does, and calls onDone once an answer comes, and
 * onDraw each time React draws it.
 */
function TestForm({
  send,
  onDone,
  onDraw,
}: {
  send: Send;
  onDone: () => void;
  onDraw?: () => void;
}) {
  onDraw?.();
  const mutation = useMutation<void, ApiError, Values>({ mutationFn: send, gcTime: 0 });
  const request = useFormRequest(mutation, fields);
  const form = useAppForm({
    defaultValues: { email: "", password: "" },
    ...request.options(Schema),
    onSubmit: async ({ value, formApi }) => {
      const sent = await request.send(formApi, value, value);
      if (sent.outcome === "done") onDone();
    },
  });

  return (
    <form.AppForm>
      <form.Form label="Test">
        <form.AppField name="email">
          {(field) => (
            <field.EmailField
              label="Email address"
              description="The one you signed up with."
              autoComplete="username"
            />
          )}
        </form.AppField>
        <form.AppField name="password">
          {(field) => (
            <field.PasswordField label="Password" autoComplete="current-password" optional />
          )}
        </form.AppField>
        <form.SubmitButton working="Sending...">Send</form.SubmitButton>
        <RequestError errors={request.summary(() => "The request failed.")} />
      </form.Form>
    </form.AppForm>
  );
}

/**
 * show renders TestForm sending with send in Strict Mode, as the app runs
 * in development, under a crash screen. It returns onDone, onDraw, and the
 * screen.
 */
async function show(send: Send) {
  const onDone = vi.fn<() => void>();
  const onDraw = vi.fn<() => void>();
  const screen = await render(
    <StrictMode>
      <CatchBoundary getResetKey={() => 0} errorComponent={() => <p>Crashed</p>}>
        <QueryClientProvider client={testQueryClient()}>
          <TestForm send={send} onDone={onDone} onDraw={onDraw} />
        </QueryClientProvider>
      </CatchBoundary>
    </StrictMode>,
  );
  return { onDone, onDraw, screen };
}

/**
 * fill types a valid email address and password.
 */
async function fill() {
  await userEvent.type(email(), "ana@example.com");
  await userEvent.type(password(), "secret");
}

const email = () => page.getByRole("textbox", { name: "Email address" });
const password = () => page.getByLabelText("Password (optional)", { exact: true });
const submit = () => page.getByRole("button", { name: /Send/ });

/**
 * icon returns the icon beside an error's words.
 */
const icon = (words: string) =>
  page.getByText(words, { exact: true }).element().parentElement?.querySelector("svg");

/**
 * inWindow says whether the elements with these words are whole inside the
 * window, with room to its edges: more than a pixel, as a scroll may stop at
 * part of one.
 */
function inWindow(...words: string[]): boolean {
  return words.every((text) => {
    const box = page.getByText(text, { exact: true }).element().getBoundingClientRect();
    return box.top > 1 && innerHeight - box.bottom > 1;
  });
}

/**
 * formElement returns the rendered `<form>` named name.
 */
function formElement(name: string): HTMLFormElement {
  const element = page.getByRole("form", { name }).element();
  if (!(element instanceof HTMLFormElement)) throw new Error("No form rendered.");
  return element;
}

/**
 * submitForm submits the form named name as Enter in a field does, past any
 * guard of its button, with focus left where it is.
 */
function submitForm(name: string): void {
  formElement(name).requestSubmit();
}

/**
 * padForm gives the form named name a window's height of space above and
 * below, as a long page has, to scroll in.
 */
function padForm(name: string): void {
  formElement(name).style.paddingBlock = "100vh";
}

/**
 * scrollPast scrolls the fields of the form named name out of the window,
 * into the space below them.
 */
function scrollPast(name: string): void {
  padForm(name);
  scrollTo(0, document.documentElement.scrollHeight);
}

describe("shared form fields", () => {
  it("label the control and describe it before any error", async () => {
    await show(async () => {});

    await expect.element(email()).toHaveAccessibleDescription("The one you signed up with.");
    await expect.element(page.getByText("Password (optional)")).toBeVisible();
    await expect.element(page.getByRole("form", { name: "Test" })).toBeVisible();
  });

  it("show errors only after the first submit, then update them as the member types", async () => {
    await show(async () => {});

    await userEvent.type(email(), "ana");
    await expect.element(email()).not.toHaveAttribute("aria-invalid", "true");

    await userEvent.click(submit());
    await expect.element(email()).toHaveAttribute("aria-invalid", "true");
    await expect
      .element(email())
      .toHaveAccessibleDescription(
        "The one you signed up with. Enter an email address, like name@example.com.",
      );

    await userEvent.type(email(), "@example.com");
    await expect.element(email()).not.toHaveAttribute("aria-invalid", "true");
  });

  it("don't draw the whole form again as the member types before any submit", async () => {
    // Given
    const { onDraw } = await show(async () => {});
    const before = onDraw.mock.calls.length;

    // When
    await userEvent.type(email(), "ana@example.com");

    // Then: counted, since a member would notice it only as slow typing in a
    // long form. Clearing an answer that never came would draw it all again.
    await expect.element(email()).toHaveValue("ana@example.com");
    expect(onDraw).toHaveBeenCalledTimes(before);
  });

  it("keep the label, the description, and the input in place as an error comes", async () => {
    // Given
    await show(async () => {});
    await userEvent.type(email(), "ana");
    const parts = [
      page.getByText("Email address", { exact: true }),
      page.getByText("The one you signed up with."),
      email(),
    ];
    const tops = () => parts.map((part) => boxOf(part).top);
    const before = tops();

    // When
    await userEvent.click(submit());

    // Then
    await expect.element(page.getByText(/^Enter an email address/)).toBeVisible();
    expect(tops()).toEqual(before);
  });

  it("move focus to the first invalid field after a submit", async () => {
    await show(async () => {});

    await userEvent.type(email(), "ana@example.com");
    await userEvent.click(submit());

    await expect.element(password()).toHaveFocus();
  });

  it("show what the button does while sending, and send once", async () => {
    const request = pending();
    const send = vi.fn<Send>(() => request.promise);
    await show(send);
    await userEvent.type(email(), "ana@example.com");
    await userEvent.type(password(), "secret");

    await userEvent.click(submit());
    await expect.element(submit()).toHaveAccessibleName("Sending...");
    await expect.element(email()).toHaveAttribute("readonly");
    // A submit that reaches the form itself, which the pending button's
    // own guard never sees.
    submitForm("Test");
    request.resolve();

    await expect.element(submit()).toHaveAccessibleName("Send");
    expect(send).toHaveBeenCalledTimes(1);
  });

  it("keep focus in the field Enter submitted from, to type on in after a failure", async () => {
    // Given
    const request = pending();
    await show(() => request.promise);
    await fill();
    await userEvent.keyboard("{Enter}");
    await expect.element(submit()).toHaveAccessibleName("Sending...");
    request.reject(new ApiError("network", { method: "POST" }));
    await expect.element(submit()).toHaveAccessibleName("Send");

    // When
    await userEvent.keyboard("s");

    // Then
    await expect.element(password()).toHaveValue("secrets");
  });

  it("let the password be shown while sending", async () => {
    // Given
    await show(() => new Promise<void>(() => {}));
    await fill();
    await userEvent.keyboard("{Enter}");
    await expect.element(submit()).toHaveAccessibleName("Sending...");

    // When
    await userEvent.click(page.getByRole("button", { name: "Show password" }));

    // Then
    await expect.element(password()).toHaveAttribute("type", "text");
  });

  it.each([{ width: phoneSize.width }, { width: fullSize.width }])(
    "show why a request failed with room under it, though Enter came from a field far above, $width px wide",
    async ({ width }) => {
      // Given
      await page.viewport(width, 200);
      await show(() => Promise.reject(new ApiError("network", { method: "POST" })));
      await fill();
      padForm("Test");
      email().element().scrollIntoView({ block: "start" });

      // When
      await userEvent.type(email(), "{Enter}");

      // Then
      await expect.element(page.getByRole("alert")).toHaveTextContent("The request failed.");
      await expect.poll(() => inWindow("The request failed.")).toBe(true);
    },
  );

  it("leave the page where it is when why a request failed shows in the window", async () => {
    // Given
    await show(() => Promise.reject(new ApiError("network", { method: "POST" })));
    await fill();
    padForm("Test");
    submit().element().scrollIntoView({ block: "center" });
    const before = scrollY;

    // When
    submitForm("Test");

    // Then
    await expect.element(page.getByRole("alert")).toHaveTextContent("The request failed.");
    expect(scrollY).toBe(before);
  });

  it("mark a refused field with an icon that screen readers skip", async () => {
    // Given
    await show(async () => {});

    // When
    await userEvent.click(submit());

    // Then
    const refused = "Enter an email address, like name@example.com.";
    await expect.element(page.getByText(refused)).toBeVisible();
    expect(icon(refused)).toHaveAttribute("aria-hidden", "true");
  });

  it("mark a failed request with an icon that screen readers skip", async () => {
    // Given
    await show(() => Promise.reject(new ApiError("network", { method: "POST" })));
    await fill();

    // When
    await userEvent.click(submit());

    // Then
    await expect.element(page.getByRole("alert")).toHaveTextContent("The request failed.");
    expect(icon("The request failed.")).toHaveAttribute("aria-hidden", "true");
  });

  it("take no paste into a code while sending", async () => {
    // Given
    await render(<CodeTestForm send={() => new Promise<void>(() => {})} />);
    await userEvent.type(code(), "123456{Enter}");
    await expect.element(page.getByRole("button", { name: "Checking..." })).toBeVisible();

    // When
    pasteCode("987654");

    // Then
    await expect.element(code()).toHaveAttribute("readonly");
    await expect.element(code()).toHaveValue("123456");
    await expect.element(page.getByRole("form")).toMatchTextContent("123456");
  });

  it("keep a shown password from capitals and spelling fixes", async () => {
    await show(async () => {});

    await userEvent.click(page.getByRole("button", { name: "Show password" }));

    await expect.element(password()).toHaveAttribute("type", "text");
    await expect.element(password()).toHaveAttribute("autocapitalize", "none");
    await expect.element(password()).toHaveAttribute("spellcheck", "false");
  });

  it("show a submit that throws on the crash screen", async () => {
    await show(broken);
    await userEvent.type(email(), "ana@example.com");
    await userEvent.type(password(), "secret");

    await userEvent.click(submit());

    await expect.element(page.getByText("Crashed")).toBeVisible();
  });
});

describe("a server refusal", () => {
  const message = "Enter the email address this link was sent to.";

  // refused renders the form, sends ana@example.com, and leaves the
  // server's refusal of it on the email field.
  async function refused() {
    const send = vi.fn<Send>(() => Promise.reject(refusal(message)));
    await show(send);
    await userEvent.type(email(), "ana@example.com");
    await userEvent.type(password(), "secret");
    await userEvent.click(submit());
    await expect
      .element(email())
      .toHaveAccessibleDescription(`The one you signed up with. ${message}`);
    return send;
  }

  it("shows on its field and takes focus there, with no summary", async () => {
    await refused();

    await expect.element(email()).toHaveFocus();
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  });

  it("scrolls its field in, though focus was there already and a failure had scrolled it out", async () => {
    // Given
    await page.viewport(phoneSize.width, 200);
    const send = vi
      .fn<Send>()
      .mockRejectedValueOnce(new ApiError("network", { method: "POST" }))
      .mockRejectedValueOnce(refusal(message));
    await show(send);
    await fill();
    padForm("Test");
    await userEvent.type(email(), "{Enter}");
    await expect.element(page.getByText("The request failed.")).toBeInTheDocument();
    await expect.poll(() => inWindow("Email address")).toBe(false);

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByText(message)).toBeInTheDocument();
    await expect.poll(() => inWindow("Email address", message)).toBe(true);
    await expect.element(email()).toHaveFocus();
  });

  it("scrolls its field in rather than the message that came with it", async () => {
    // Given
    await page.viewport(phoneSize.width, 200);
    const both = new ApiError("http", {
      method: "POST",
      status: unprocessable,
      problem: {
        status: unprocessable,
        title: "Invalid input",
        errors: [
          { location: "body.email", message },
          { location: "body.secret", message: "Enter a valid value." },
        ],
      },
    });
    await show(() => Promise.reject(both));
    await fill();
    await userEvent.click(email());
    scrollPast("Test");
    expect(inWindow("Email address")).toBe(false);

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByRole("alert")).toBeInTheDocument();
    await expect.poll(() => inWindow("Email address", message)).toBe(true);
    await expect.element(email()).toHaveFocus();
  });

  it("leaves the page where it is when its whole field is in the window", async () => {
    // Given
    await show(() => Promise.reject(refusal(message)));
    await fill();
    padForm("Test");
    formElement("Test").scrollIntoView({ block: "start" });
    scrollBy(0, innerHeight / 4);
    const before = scrollY;
    expect(inWindow("Email address")).toBe(true);

    // When
    submitForm("Test");

    // Then
    // The form moves focus to the field, then brings it into the window.
    await expect.element(email()).toHaveFocus();
    expect(scrollY).toBe(before);
  });

  it("stays when the member leaves the field or edits another", async () => {
    await refused();

    await userEvent.type(password(), "2");

    await expect.element(email()).toHaveAttribute("aria-invalid", "true");
  });

  it("clears when the field changes and returns with the refused value", async () => {
    await refused();

    await userEvent.type(email(), "m");
    await expect.element(email()).not.toHaveAttribute("aria-invalid", "true");

    await userEvent.keyboard("{Backspace}");
    await expect.element(email()).toHaveAttribute("aria-invalid", "true");
  });

  it("keeps the refused value from being sent again", async () => {
    const send = await refused();

    await userEvent.click(submit());

    await expect.element(email()).toHaveFocus();
    expect(send).toHaveBeenCalledTimes(1);
  });

  it("of an input the form does not render shows in the summary, on no field", async () => {
    await show(refusingSecret);
    await fill();

    await userEvent.click(submit());

    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent("The request failed.Enter a valid value.");
    await expect.element(submit()).toHaveFocus();
    await expect.element(email()).not.toHaveAttribute("aria-invalid", "true");
    await expect.element(password()).not.toHaveAttribute("aria-invalid", "true");
  });
});

describe("a form request", () => {
  it("reports an answer once", async () => {
    const { onDone } = await show(async () => {});
    await fill();

    await userEvent.click(submit());

    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
  });

  it("ignores an answer that comes after its form is gone", async () => {
    const request = pending();
    const send = vi.fn<Send>(() => request.promise);
    const { onDone, screen } = await show(send);
    await fill();
    await userEvent.click(submit());
    await waitFor(() => expect(send).toHaveBeenCalled());

    // The member follows a link away while the request runs.
    await screen.unmount();
    request.resolve();
    // The awaited code resumes a task after the request settles.
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(onDone).not.toHaveBeenCalled();
  });

  it("lets another form's failure scroll in while it is refused", async () => {
    // Given
    await page.viewport(phoneSize.width, 200);
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <ServerTestForm send={async () => {}} />
        <TestForm
          send={() => Promise.reject(new ApiError("network", { method: "POST" }))}
          onDone={() => {}}
        />
      </QueryClientProvider>,
    );
    submitForm("Server test");
    await expect.element(host()).toHaveAttribute("aria-invalid", "true");
    await fill();
    padForm("Test");
    email().element().scrollIntoView({ block: "end" });

    // When
    await userEvent.type(email(), "{Enter}");

    // Then
    await expect.element(page.getByRole("alert")).toHaveTextContent("The request failed.");
    await expect.poll(() => inWindow("The request failed.")).toBe(true);
    await expect.element(host()).toHaveAttribute("aria-invalid", "true");
  });
});

const CodeSchema = z.object({ code: z.string().length(6, { error: "Enter all 6 digits." }) });

/**
 * CodeTestForm is a form with one code field, six digits, whose label has an
 * action, sending with send.
 */
function CodeTestForm({ send }: { send?: () => Promise<void> }) {
  const form = useAppForm({
    defaultValues: { code: "" },
    validationLogic: revalidateLogic(),
    validators: { onDynamic: CodeSchema },
    onSubmit: send,
  });

  return (
    <form.AppForm>
      <form.Form label="Code test">
        <form.AppField name="code">
          {(field) => (
            <field.CodeField
              label="Authenticator code"
              description="The six digits your app shows."
              length={6}
              pattern="^\d+$"
              inputMode="numeric"
              paste={(text) => text.replace(/\s/g, "")}
              labelAction={<button type="button">Use a backup code</button>}
            />
          )}
        </form.AppField>
        <form.SubmitButton working="Checking...">Check</form.SubmitButton>
      </form.Form>
    </form.AppForm>
  );
}

const code = () => page.getByRole("textbox", { name: "Authenticator code" });

/**
 * pasteCode pastes text into the code field.
 */
function pasteCode(text: string): void {
  const data = new DataTransfer();
  data.setData("text/plain", text);
  code()
    .element()
    .dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true }));
}

describe("a code field", () => {
  it("is named by its label, with its action beside it and its description read", async () => {
    await render(<CodeTestForm />);

    await expect.element(code()).toHaveAccessibleDescription("The six digits your app shows.");
    await expect.element(code()).toHaveAttribute("inputmode", "numeric");
    await expect.element(page.getByRole("button", { name: "Use a backup code" })).toBeVisible();
  });

  it("shows its check's error after a submit", async () => {
    await render(<CodeTestForm />);

    await userEvent.click(page.getByRole("button", { name: "Check" }));

    await expect.element(code()).toHaveAttribute("aria-invalid", "true");
    await expect
      .element(code())
      .toHaveAccessibleDescription("The six digits your app shows. Enter all 6 digits.");
  });

  it("takes a pasted code through paste, e.g. without its spaces", async () => {
    await render(<CodeTestForm />);
    await userEvent.click(code());

    pasteCode("123 456");

    await expect.element(code()).toHaveValue("123456");
  });

  it("puts its action on the label's line but after the field in Tab order", async () => {
    await render(<CodeTestForm />);
    const action = page.getByRole("button", { name: "Use a backup code" });

    await userEvent.click(code());
    await userEvent.tab();

    await expect.element(action).toHaveFocus();
    await expect
      .element(page.getByText("Authenticator code", { exact: true }))
      .toBeInside(() => stripOf(action));
  });

  it("puts its action on the label's line on a phone too", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);

    // When
    await render(<CodeTestForm />);

    // Then
    await expect
      .element(page.getByText("Authenticator code", { exact: true }))
      .toBeInside(() => stripOf(page.getByRole("button", { name: "Use a backup code" })));
  });

  it("puts its action under the field once large text leaves the label no room", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    doubleTextSize();

    // When it shows where long words may break anywhere, as on a settings page.
    await render(
      <div className="wrap-anywhere">
        <CodeTestForm />
      </div>,
    );

    // Then its words stand whole: text at 200% loses nothing (WCAG 2.2, 1.4.4).
    const action = page.getByRole("button", { name: "Use a backup code" });
    await expect.element(action).toBeBelow(code());
    await expect.element(action).toBeInside(page.getByRole("form", { name: "Code test" }));
    const label = page.getByText("Authenticator code", { exact: true });
    const lines = new Set(boxesOf(label.element()).map((box) => box.top));
    expect(lines.size).toBeLessThanOrEqual("Authenticator code".split(" ").length);
  });

  it("keeps its error right under the field where its action stands under it too", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    doubleTextSize();
    await render(<CodeTestForm />);

    // When
    await userEvent.click(page.getByRole("button", { name: "Check" }));

    // Then
    await expect
      .element(page.getByRole("button", { name: "Use a backup code" }))
      .toBeBelow(page.getByText("Enter all 6 digits."));
  });
});

const ServerSchema = z
  .object({
    host: z.string().regex(/\S/),
    port: z.string(),
    mode: z.enum(["tls", "none"]),
    username: z.string(),
    password: z.string(),
  })
  .refine((value) => value.mode !== "none" || !value.username, {
    path: ["mode"],
    error: "Choose TLS to sign in.",
  });
type ServerValues = z.infer<typeof ServerSchema>;
type ServerMeta = { action: "test" | "save" };
const saveMeta: ServerMeta = { action: "save" };
const serverStart: ServerValues = {
  host: "",
  port: "465",
  mode: "tls",
  username: "",
  password: "",
};

const modes = [
  { value: "tls", label: "TLS", description: "Encrypted." },
  { value: "none", label: "None", description: "Not encrypted." },
] as const;

/**
 * ServerTestForm holds another service's settings in the text, choice, and
 * password kinds, with two submit buttons; send gets the values and which
 * button sent them.
 */
function ServerTestForm({
  send,
}: {
  send: (value: ServerValues, action: string) => Promise<void>;
}) {
  const form = useAppForm({
    defaultValues: serverStart,
    validationLogic: revalidateLogic(),
    validators: { onDynamic: ServerSchema },
    onSubmitMeta: saveMeta,
    onSubmit: ({ value, meta }) => send(value, meta.action),
  });

  return (
    <form.AppForm>
      <form.Form label="Server test">
        <form.AppField name="host">
          {(field) => (
            <field.TextField
              label="Server"
              description="The host name."
              autoComplete="off"
              text="literal"
            />
          )}
        </form.AppField>
        <form.AppField name="mode">
          {(field) => <field.ChoiceField label="Security" options={modes} />}
        </form.AppField>
        <form.AppField name="port">
          {(field) => (
            <field.TextField label="Port" autoComplete="off" inputMode="numeric" width="short" />
          )}
        </form.AppField>
        <form.AppField name="username">
          {(field) => <field.TextField label="Username" autoComplete="off" text="literal" />}
        </form.AppField>
        <form.AppField name="password">
          {(field) => <field.PasswordField label="Password" autoComplete="off" />}
        </form.AppField>
        <form.SubmitButton action="test" working="Saving...">
          Save and test
        </form.SubmitButton>
        <form.SubmitButton action="save" variant="outline" working="Saving...">
          Save only
        </form.SubmitButton>
      </form.Form>
    </form.AppForm>
  );
}

const host = () => page.getByRole("textbox", { name: "Server" });
const saveAndTest = () => page.getByRole("button", { name: "Save and test" });
const saveOnly = () => page.getByRole("button", { name: "Save only" });

describe("the text, choice, and password kinds", () => {
  it("type a literal value without capitals or spelling fixes, and a port on a number pad", async () => {
    await render(<ServerTestForm send={async () => {}} />);

    await expect.element(host()).toHaveAttribute("autocapitalize", "none");
    await expect.element(host()).toHaveAttribute("spellcheck", "false");
    await expect.element(host()).toHaveAccessibleDescription("The host name.");
    const port = page.getByRole("textbox", { name: "Port" });
    await expect.element(port).toHaveAttribute("inputmode", "numeric");
    await expect.element(port).toHaveAttribute("type", "text");
  });

  // "off" is a value that is not the member's own, whichever field holds it.
  it("keep password managers out of every value that is not the member's", async () => {
    await render(<ServerTestForm send={async () => {}} />);

    const username = page.getByRole("textbox", { name: "Username" });
    const serverPassword = page.getByLabelText("Password", { exact: true });
    await expect.element(serverPassword).toBeVisible();
    for (const control of [host(), username, serverPassword]) {
      expect(control.element()).toHaveAttribute("data-1p-ignore");
      expect(control.element()).toHaveAttribute("data-lpignore", "true");
      expect(control.element()).toHaveAttribute("data-bwignore");
      expect(control.element()).toHaveAttribute("data-form-type", "other");
    }
    // Browsers ignore "off" on a password; "new-password" keeps them from
    // filling a saved one.
    await expect
      .element(page.getByLabelText("Password", { exact: true }))
      .toHaveAttribute("autocomplete", "new-password");
  });

  // The member's own sign-in is what a password manager is for.
  it("leave the member's own email address and password to password managers", async () => {
    await show(async () => {});

    await expect.element(password()).toHaveAttribute("autocomplete", "current-password");
    for (const control of [email(), password()]) {
      expect(control.element()).not.toHaveAttribute("data-1p-ignore");
      expect(control.element()).not.toHaveAttribute("data-lpignore");
      expect(control.element()).not.toHaveAttribute("data-bwignore");
      expect(control.element()).not.toHaveAttribute("data-form-type");
    }
  });

  it("choose an option by keyboard, under the label as its group's name", async () => {
    const send = vi.fn<(value: ServerValues, action: string) => Promise<void>>(async () => {});
    await render(<ServerTestForm send={send} />);
    await userEvent.type(host(), "smtp.example.com");

    await expect.element(page.getByRole("radiogroup", { name: "Security" })).toBeVisible();
    await expect
      .element(page.getByRole("radio", { name: "TLS" }))
      .toHaveAccessibleDescription("Encrypted.");
    // The radio itself sits under its drawn dot; its label takes the click.
    await userEvent.click(page.getByText("TLS", { exact: true }));
    await userEvent.keyboard("{ArrowDown}");
    await expect.element(page.getByRole("radio", { name: "None" })).toBeChecked();
    // The line about an option is part of its row: pressing it chooses it.
    await userEvent.click(page.getByText("Encrypted.", { exact: true }));
    await expect.element(page.getByRole("radio", { name: "TLS" })).toBeChecked();
    await userEvent.keyboard("{ArrowDown}");
    await userEvent.click(saveOnly());

    await waitFor(() =>
      expect(send).toHaveBeenCalledWith(expect.objectContaining({ mode: "none" }), "save"),
    );
  });

  it("move focus to a refused choice's checked radio, which names the error", async () => {
    await render(<ServerTestForm send={async () => {}} />);
    await userEvent.type(host(), "smtp.example.com");
    await userEvent.type(page.getByRole("textbox", { name: "Username" }), "amplop");

    await userEvent.click(page.getByText("None", { exact: true }));
    await userEvent.click(saveOnly());

    const none = page.getByRole("radio", { name: "None" });
    await expect.element(none).toHaveFocus();
    await expect.element(none).toHaveAccessibleDescription("Not encrypted. Choose TLS to sign in.");
  });

  it("send with the pressed button's action, which alone shows it is working", async () => {
    const request = pending();
    const send = vi.fn<(value: ServerValues, action: string) => Promise<void>>(
      () => request.promise,
    );
    await render(<ServerTestForm send={send} />);
    await userEvent.type(host(), "smtp.example.com");

    await userEvent.click(saveOnly());
    const working = page.getByRole("button", { name: "Saving..." });
    await expect.element(working).toHaveAttribute("data-action", "save");
    await expect.element(saveAndTest()).toBeDisabled();
    await expect
      .element(page.getByRole("radiogroup", { name: "Security" }))
      .toHaveAttribute("aria-readonly", "true");
    request.resolve();

    await expect.element(saveAndTest()).toBeEnabled();
    expect(send).toHaveBeenCalledWith(expect.anything(), "save");
  });

  it("send Enter in a field with the first button's action", async () => {
    const send = vi.fn<(value: ServerValues, action: string) => Promise<void>>(async () => {});
    await render(<ServerTestForm send={send} />);

    await userEvent.type(host(), "smtp.example.com{Enter}");

    await waitFor(() => expect(send).toHaveBeenCalledWith(expect.anything(), "test"));
  });
});

// The message editor's rows, as compose and reply use them.

const MessageSchema = z.object({
  connectedAccountId: z.int().min(1, { error: "Choose an account." }),
  to: z.array(z.string()).min(1, { error: "Add a recipient." }),
  subject: z.string(),
  body: z.string(),
});
type MessageValues = z.infer<typeof MessageSchema>;
const account: ListedAccount = listedAccount(7, "studio@example.com", 1);
const addressRule = emailAddress(z.string());

/**
 * MessageTestForm is a message editor's rows, sending with send.
 */
function MessageTestForm({
  send,
  from = account,
}: {
  send: (value: MessageValues) => Promise<void>;
  from?: ListedAccount;
}) {
  const mutation = useMutation<void, ApiError, MessageValues>({ mutationFn: send, gcTime: 0 });
  const request = useFormRequest(mutation, ["connectedAccountId", "to", "body"]);
  const form = useAppForm({
    defaultValues: { connectedAccountId: 0, to: [] as string[], subject: "", body: "" },
    ...request.options(MessageSchema),
    onSubmit: async ({ value, formApi }) => {
      await request.send(formApi, value, value);
    },
  });

  return (
    <form.AppForm>
      <form.Form label="Message">
        <form.AppField name="connectedAccountId">
          {(field) => (
            <field.FromField label="From" accounts={[from]} description="About this account." />
          )}
        </form.AppField>
        <form.AppField name="to">
          {(field) => (
            <field.RecipientsField
              label="To"
              isAddress={(value) => addressRule.safeParse(value).success}
            />
          )}
        </form.AppField>
        <form.AppField name="subject">
          {(field) => <field.SubjectField label="Subject" />}
        </form.AppField>
        <form.AppField name="body">
          {(field) => <field.MessageField label="Message" focus="mount" />}
        </form.AppField>
        <form.SubmitButton working="Sending...">Send</form.SubmitButton>
      </form.Form>
    </form.AppForm>
  );
}

describe("message editor rows", () => {
  it("focus the message when asked, and tie each row to its note and error", async () => {
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <MessageTestForm send={async () => {}} />
      </QueryClientProvider>,
    );
    const from = page.getByRole("button", { name: /From/ });
    const to = page.getByRole("textbox", { name: "To" });

    await expect.element(page.getByRole("textbox", { name: "Message" })).toHaveFocus();
    await expect.element(from).toHaveAccessibleDescription("About this account.");

    await userEvent.click(page.getByRole("button", { name: "Send" }));
    await expect.element(from).toHaveFocus();
    await expect.element(to).toHaveAccessibleDescription("Add a recipient.");
    await expect.element(to).toHaveAttribute("aria-invalid", "true");
  });

  it("lock every row while the form sends", async () => {
    const request = pending();
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <MessageTestForm send={() => request.promise} />
      </QueryClientProvider>,
    );
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option", { name: "studio@example.com" }));
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");

    await userEvent.click(page.getByRole("button", { name: "Send" }));

    await expect.element(page.getByRole("button", { name: /From/ })).toBeDisabled();
    await expect.element(page.getByRole("textbox", { name: "To" })).toHaveAttribute("readonly");
    await expect
      .element(page.getByRole("textbox", { name: "Subject" }))
      .toHaveAttribute("readonly");
    await expect
      .element(page.getByRole("textbox", { name: "Message" }))
      .toHaveAttribute("readonly");
    request.resolve();
    await expect
      .element(page.getByRole("textbox", { name: "Message" }))
      .not.toHaveAttribute("readonly");
  });

  it("show long values whole: an account in the open list and a row's error", async () => {
    // Given
    // The longest local part and a long label (RFC 5321, section 4.5.3.1).
    const address = `${"a".repeat(64)}@${"b".repeat(63)}.com`;
    const word = "x".repeat(120);
    // Too narrow for either on one line.
    await page.viewport(phoneSize.width, phoneSize.height);
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <MessageTestForm
          from={listedAccount(7, address, 1)}
          send={() => Promise.reject(refusal(`${word} can't be sent.`, "body.body"))}
        />
      </QueryClientProvider>,
    );

    // When
    await userEvent.click(page.getByRole("button", { name: /From/ }));

    // Then
    const option = page.getByRole("option");
    await expect.element(option.getByText(address)).toBeInside(option);
    await expect.element(option.getByText(address)).not.toBeCutOff();

    // When
    await userEvent.click(option);
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
    await userEvent.click(page.getByRole("button", { name: "Send" }));

    // Then
    await expect.element(page.getByText(`${word} can't be sent.`)).toBeVisible();
    const error = page.getByText(`${word} can't be sent.`).element().closest("div");
    if (!error) throw new Error("no error");
    await expect.element(error).toBeInside(page.getByRole("form", { name: "Message" }));
    await expect.element(error).not.toBeCutOff();
  });
});

/**
 * FolderForm is a form with one select field, Folder, over options that
 * nest, sending what was chosen to send. refused, when given, is why every
 * choice is refused.
 */
function FolderForm({
  send,
  refused,
}: {
  send: (folder: string) => void | Promise<void>;
  refused?: string;
}) {
  const form = useAppForm({
    defaultValues: { folder: "top" },
    validators: { onSubmit: () => (refused ? { fields: { folder: refused } } : undefined) },
    onSubmit: ({ value }) => send(value.folder),
  });
  return (
    <form.AppForm>
      <form.Form label="Folder test">
        <form.AppField name="folder">
          {(field) => (
            <field.SelectField
              label="Folder"
              description="Where it goes."
              optional
              options={[
                { value: "top", label: "Nothing, at the top" },
                { value: "work", label: "Archive", whole: "Work/Archive", depth: 1 },
                { value: "home", label: "Archive", whole: "Home/Archive", depth: 1 },
              ]}
            />
          )}
        </form.AppField>
        <form.SubmitButton working="Saving...">Save</form.SubmitButton>
      </form.Form>
    </form.AppForm>
  );
}

describe("the select kind", () => {
  it("names each option by its whole name, shows the choice so, and sends its value", async () => {
    const send = vi.fn<(folder: string) => void>();
    await render(<FolderForm send={send} />);

    const folder = page.getByRole("button", { name: /Folder/ });
    await expect.element(folder).toHaveAccessibleDescription("Where it goes.");
    await userEvent.click(folder);
    // Two options share a name in the list; each is heard by its whole one.
    await expect.element(page.getByRole("option", { name: "Work/Archive" })).toBeVisible();
    await userEvent.click(page.getByRole("option", { name: "Home/Archive" }));
    await expect.element(folder).toHaveTextContent("Home/Archive");
    await userEvent.click(page.getByRole("button", { name: "Save" }));

    expect(send).toHaveBeenCalledWith("home");
  });

  it("scrolls in whole, label to error, when it is refused", async () => {
    // Given
    await page.viewport(phoneSize.width, 300);
    const refused = "Choose another folder.";
    await render(<FolderForm send={() => {}} refused={refused} />);
    padForm("Folder test");
    // Its button in the window, so focus alone scrolls nothing.
    page
      .getByRole("button", { name: /Folder/ })
      .element()
      .scrollIntoView({ block: "start" });
    expect(inWindow("Folder (optional)")).toBe(false);

    // When
    submitForm("Folder test");

    // Then
    await expect.element(page.getByText(refused)).toBeInTheDocument();
    await expect.poll(() => inWindow("Folder (optional)", refused)).toBe(true);
    await expect.element(page.getByRole("button", { name: /Folder/ })).toHaveFocus();
  });
});

/**
 * wordColor returns the colour element's words are drawn in.
 */
function wordColor(element: Element): string {
  return getComputedStyle(element).color;
}

/**
 * faded says whether element, or a box around it in its form, is drawn at
 * less than full strength.
 */
function faded(element: Element): boolean {
  for (let box: Element | null = element; box && box.tagName !== "FORM"; box = box.parentElement)
    if (getComputedStyle(box).opacity !== "1") return true;
  return false;
}

/**
 * EveryKindForm is a form with each stacked kind of field, that sends for
 * ever.
 */
function EveryKindForm() {
  const form = useAppForm({
    defaultValues: { name: "Ana", mode: "tls", folder: "work", code: "123456", secret: "secret" },
    onSubmit: () => new Promise<void>(() => {}),
  });
  return (
    <form.AppForm>
      <form.Form label="Every kind">
        <form.AppField name="name">
          {(field) => <field.TextField label="Name" autoComplete="off" />}
        </form.AppField>
        <form.AppField name="mode">
          {(field) => <field.ChoiceField label="Security" options={modes} />}
        </form.AppField>
        <form.AppField name="folder">
          {(field) => (
            <field.SelectField label="Folder" options={[{ value: "work", label: "Work" }]} />
          )}
        </form.AppField>
        <form.AppField name="code">
          {(field) => (
            <field.CodeField label="Code" length={6} pattern="^\d+$" inputMode="numeric" />
          )}
        </form.AppField>
        <form.AppField name="secret">
          {(field) => <field.PasswordField label="Password" autoComplete="off" />}
        </form.AppField>
        <form.SubmitButton working="Saving...">Save</form.SubmitButton>
      </form.Form>
    </form.AppForm>
  );
}

/**
 * stackedWords returns the labels and the values EveryKindForm draws.
 */
const stackedWords = () => [
  ...["Name", "Security", "TLS", "Folder", "Work", "Code", "6", "Password"].map((text) =>
    page.getByText(text, { exact: true }).first().element(),
  ),
  page.getByRole("textbox", { name: "Name" }).element(),
  page.getByLabelText("Password", { exact: true }).element(),
];

/**
 * rowWords returns the values a filled MessageTestForm draws.
 */
const rowWords = () => [
  page.getByRole("button", { name: /From/ }).getByText("studio@example.com").element(),
  page.getByText("ana@example.com").element(),
  page.getByRole("textbox", { name: "Subject" }).element(),
  page.getByRole("textbox", { name: "Message" }).element(),
];

/**
 * boxColors returns the distinct background colours of EveryKindForm's
 * boxes: an input's, a select's, a code's, and a password's.
 */
function boxColors(): string[] {
  const boxes = [
    page.getByRole("textbox", { name: "Name" }).element(),
    page.getByRole("button", { name: /Folder/ }).element(),
    page.getByText("6", { exact: true }).element(),
    page.getByLabelText("Password", { exact: true }).element().parentElement,
  ];
  return [...new Set(boxes.flatMap((box) => (box ? [getComputedStyle(box).backgroundColor] : [])))];
}

/**
 * pressOnly presses button and moves no focus to it, as a script does and
 * an assistive tool may; a mouse and a finger do move it.
 */
function pressOnly(button: Locator): void {
  const element = button.element();
  if (element instanceof HTMLElement) element.click();
}

describe("a field while its form sends", () => {
  it("turns grey, whichever kind, and keeps its focus ring whole", async () => {
    // Given
    await render(<EveryKindForm />);
    const rest = stackedWords().map(wordColor);
    await userEvent.click(page.getByRole("textbox", { name: "Name" }));

    // When
    await userEvent.keyboard("{Enter}");
    await expect.element(page.getByRole("button", { name: "Saving..." })).toBeVisible();

    // Then
    await expect
      .poll(() => stackedWords().filter((word, index) => wordColor(word) === rest[index]))
      .toEqual([]);
    await expect.poll(() => stackedWords().filter(faded)).toEqual([]);
    await expect
      .element(page.getByRole("textbox", { name: "Name" }))
      .toHaveStyle("outline-style: solid");
  });

  it.each(["light", "dark"])("has one grey box, whichever kind, in %s", async (theme) => {
    // Given
    const html = document.documentElement;
    onTestFinished(() => html.classList.remove("dark"));
    html.classList.toggle("dark", theme === "dark");
    await render(<EveryKindForm />);
    const [rest, ...others] = boxColors();
    expect(others).toEqual([]);

    // When
    await userEvent.click(page.getByRole("button", { name: "Save" }));
    await expect.element(page.getByRole("button", { name: "Saving..." })).toBeVisible();

    // Then
    // One check, as the colours change over a transition: they are one at
    // rest too.
    await expect
      .poll(() => {
        const colors = boxColors();
        return { colors: colors.length, atRest: colors.includes(rest ?? "") };
      })
      .toEqual({ colors: 1, atRest: false });
  });

  // The box has round corners and the input inside square ones.
  it("paints nothing of its own inside a password's box in the dark theme", async () => {
    // Given
    const html = document.documentElement;
    onTestFinished(() => html.classList.remove("dark"));
    html.classList.add("dark");
    await render(<EveryKindForm />);

    // When
    await userEvent.click(page.getByRole("button", { name: "Save" }));
    await expect.element(page.getByRole("button", { name: "Saving..." })).toBeVisible();

    // Then
    const secret = page.getByLabelText("Password", { exact: true }).element();
    await expect.poll(() => secret.getAnimations().length).toBe(0);
    expect(secret).toHaveStyle("background-color: transparent");
  });

  it("moves focus to the pressed button when the press moved none from a select", async () => {
    // Given
    await render(<FolderForm send={() => new Promise<void>(() => {})} />);
    const folder = page.getByRole("button", { name: /Folder/ });
    folder.element().focus();
    await expect.element(folder).toHaveFocus();

    // When
    pressOnly(page.getByRole("button", { name: "Save" }));

    // Then
    await expect.element(folder).toBeDisabled();
    await expect.element(page.getByRole("button", { name: "Saving..." })).toHaveFocus();
  });

  it("moves focus to the pressed button when the press moved none from another button", async () => {
    // Given
    await render(<ServerTestForm send={() => new Promise<void>(() => {})} />);
    await userEvent.type(host(), "smtp.example.com");
    saveOnly().element().focus();
    await expect.element(saveOnly()).toHaveFocus();

    // When
    pressOnly(saveAndTest());

    // Then
    await expect.element(saveOnly()).toBeDisabled();
    await expect.element(page.getByRole("button", { name: "Saving..." })).toHaveFocus();
  });

  it("keeps focus in the message when a press on the button moved none", async () => {
    // Given
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <MessageTestForm send={() => new Promise<void>(() => {})} />
      </QueryClientProvider>,
    );
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option", { name: "studio@example.com" }));
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
    const text = page.getByRole("textbox", { name: "Message" });
    await userEvent.click(text);

    // When
    pressOnly(page.getByRole("button", { name: "Send" }));

    // Then
    await expect.element(page.getByRole("button", { name: "Sending..." })).toBeVisible();
    await expect.element(text).toHaveFocus();
  });

  it("turns grey in the message editor too", async () => {
    // Given
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <MessageTestForm send={() => new Promise<void>(() => {})} />
      </QueryClientProvider>,
    );
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option", { name: "studio@example.com" }));
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
    const rest = rowWords().map(wordColor);

    // When
    await userEvent.click(page.getByRole("button", { name: "Send" }));
    await expect.element(page.getByRole("button", { name: "Sending..." })).toBeVisible();

    // Then
    await expect
      .poll(() => rowWords().filter((word, index) => wordColor(word) === rest[index]))
      .toEqual([]);
    await expect.poll(() => rowWords().filter(faded)).toEqual([]);
  });
});
