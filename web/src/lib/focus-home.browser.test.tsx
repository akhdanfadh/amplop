import { useEffect, useRef, useState, type ReactElement } from "react";
import { createPortal } from "react-dom";
import {
  Button,
  CheckboxButton,
  CheckboxField,
  Dialog,
  Menu,
  MenuItem,
  MenuTrigger,
  Modal,
  ModalOverlay,
  Popover,
} from "react-aria-components";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { focusRingCut, ringUnlessTold } from "@/test/focus-ring";
import { rightPress, tap } from "@/test/press";
import { twoFrames } from "@/test/wait";
import { hasGoneOn, useFocusHome } from "./focus-home";

/**
 * Section is a page's section whose heading is its focus home, around a button
 * that goes once pressed, or once gone.
 */
function Section({ gone = false }: { gone?: boolean }): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const [pressed, setPressed] = useState(false);
  useFocusHome(section, () => heading.current);
  return (
    <main>
      <section ref={section}>
        <h2 ref={heading} tabIndex={-1}>
          Accounts
        </h2>
        {!pressed && !gone && (
          <Button type="button" onPress={() => setPressed(true)}>
            Check now
          </Button>
        )}
      </section>
      <iframe title="Message" sandbox="" />
    </main>
  );
}

/**
 * Quiet is an empty part of the page that keeps a click from the page's own
 * listeners, as a list's row does.
 */
function Quiet(): ReactElement {
  const words = useRef<HTMLParagraphElement>(null);
  useEffect(() => {
    words.current?.addEventListener("click", (event) => event.stopPropagation());
  }, []);
  return <p ref={words}>Nothing here</p>;
}

/**
 * BesidePage is a layer beside the page, which stays in use, with one button.
 */
function BesidePage({ name }: { name: string }): ReactElement {
  return (
    <div data-layer="" style={{ position: "fixed", bottom: 0, right: 0 }}>
      <button type="button">{name}</button>
    </div>
  );
}

/**
 * Page is a page whose section holds two buttons, First and Check now, which
 * goes once gone and is disabled while waiting. The section's home is its
 * heading, or First once toFirst. The page stops what it hears of focus on
 * Check now and of clicks on its empty part. Outside the section are
 * Elsewhere, unless left, a tall space, and, each in a layer of its own, a
 * window's button while floating and a toast's while toast, both beside the
 * page, and a menu's while menu, which covers it.
 */
function Page({
  gone = false,
  waiting = false,
  left = false,
  floating = false,
  toast = false,
  menu = false,
  toFirst = false,
}: {
  gone?: boolean;
  waiting?: boolean;
  left?: boolean;
  floating?: boolean;
  toast?: boolean;
  menu?: boolean;
  toFirst?: boolean;
}): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const first = useRef<HTMLButtonElement>(null);
  useFocusHome(section, () => (toFirst ? first.current : heading.current));
  return (
    <main>
      <Quiet />
      {!left && <button type="button">Elsewhere</button>}
      <section ref={section}>
        <h2 ref={heading} tabIndex={-1}>
          Accounts
        </h2>
        <button ref={first} type="button">
          First
        </button>
        {!gone && (
          <span
            onFocus={(event) => event.nativeEvent.stopImmediatePropagation()}
            onBlur={(event) => event.nativeEvent.stopImmediatePropagation()}
          >
            <button type="button" disabled={waiting}>
              Check now
            </button>
          </span>
        )}
      </section>
      <div style={{ height: "300vh" }} />
      {floating && createPortal(<BesidePage name="Window" />, document.body)}
      {toast && createPortal(<BesidePage name="Toast" />, document.body)}
      {menu && createPortal(<button type="button">Label</button>, document.body)}
    </main>
  );
}

/**
 * Field is a page whose text field, above a tall space, is disabled while
 * waiting.
 */
function Field({ waiting = false }: { waiting?: boolean }): ReactElement {
  return (
    <main>
      <input aria-label="Name" disabled={waiting} />
      <div style={{ height: "300vh" }} />
    </main>
  );
}

/**
 * Asks is a section, its heading its home, whose Remove opens a dialog with
 * steps in a region of their own. Its Continue opens a second one, whose
 * Delete closes both and takes Remove away; Keep closes the first.
 */
function Asks(): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const steps = useRef<HTMLDivElement>(null);
  const title = useRef<HTMLHeadingElement>(null);
  const [asking, setAsking] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [removed, setRemoved] = useState(false);
  useFocusHome(section, () => heading.current);
  useFocusHome(steps, () => title.current);
  const remove = () => {
    setDeleting(false);
    setAsking(false);
    setRemoved(true);
  };
  return (
    <section ref={section}>
      <h1 ref={heading} tabIndex={-1}>
        Accounts
      </h1>
      {!removed && <Button onPress={() => setAsking(true)}>Remove</Button>}
      <Modal isOpen={asking} onOpenChange={setAsking}>
        <Dialog aria-label="Remove the account?">
          <div ref={steps}>
            <h2 ref={title} tabIndex={-1}>
              Step 1
            </h2>
            <Button onPress={() => setAsking(false)}>Keep</Button>
            <Button onPress={() => setDeleting(true)}>Continue</Button>
          </div>
        </Dialog>
      </Modal>
      <Modal isOpen={deleting} onOpenChange={setDeleting}>
        <Dialog aria-label="Delete its mail?">
          <Button onPress={remove}>Delete</Button>
        </Dialog>
      </Modal>
    </section>
  );
}

/**
 * Dismissed is a section, its heading its home, whose Remove opens a dialog
 * that a press outside it closes. Remove is disabled while waiting, and goes
 * once gone.
 */
function Dismissed({
  gone = false,
  waiting = false,
}: {
  gone?: boolean;
  waiting?: boolean;
}): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const [asking, setAsking] = useState(false);
  useFocusHome(section, () => heading.current);
  return (
    <section ref={section}>
      <h1 ref={heading} tabIndex={-1}>
        Accounts
      </h1>
      {!gone && (
        <Button isDisabled={waiting} onPress={() => setAsking(true)}>
          Remove
        </Button>
      )}
      <ModalOverlay
        isOpen={asking}
        onOpenChange={setAsking}
        isDismissable
        data-testid="scrim"
        style={{ position: "fixed", inset: 0 }}
      >
        <Modal style={{ margin: "5rem" }}>
          <Dialog aria-label="Remove the account?">
            <Button>Keep</Button>
          </Dialog>
        </Modal>
      </ModalOverlay>
    </section>
  );
}

/**
 * Mailbox is a page with an empty part and a section, its heading its home,
 * whose More opens a menu: Star changes nothing, Report spam takes More away. A
 * window over the page, a layer of its own, holds a field, Subject.
 */
function Mailbox(): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const [reported, setReported] = useState(false);
  useFocusHome(section, () => heading.current);
  return (
    <main>
      <p>Nothing here</p>
      <section ref={section}>
        <h1 ref={heading} tabIndex={-1}>
          Accounts
        </h1>
        {!reported && (
          <MenuTrigger>
            <Button>More</Button>
            <Popover>
              <Menu>
                <MenuItem>Star</MenuItem>
                <MenuItem onAction={() => setReported(true)}>Report spam</MenuItem>
              </Menu>
            </Popover>
          </MenuTrigger>
        )}
      </section>
      {createPortal(<input aria-label="Subject" />, document.body)}
    </main>
  );
}

/**
 * Rename is a section, its heading its home, with a field that closes as it
 * loses focus and a button to go to.
 */
function Rename(): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const [open, setOpen] = useState(true);
  useFocusHome(section, () => heading.current);
  return (
    <section ref={section}>
      <h1 ref={heading} tabIndex={-1}>
        Accounts
      </h1>
      {open && <input aria-label="Name" onBlur={() => setOpen(false)} />}
      <Button>Next</Button>
    </section>
  );
}

/**
 * Narrow is a section, its heading its home, with a link that shows only while
 * the section is narrower than 512 px.
 */
function Narrow(): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  useFocusHome(section, () => heading.current);
  return (
    <section ref={section} className="@container">
      <h1 ref={heading} tabIndex={-1}>
        Accounts
      </h1>
      <a href="#add" className="@lg:hidden">
        Add
      </a>
    </section>
  );
}

/**
 * Still is a link called name that opens nothing here.
 */
function Still({ name }: { name: string }): ReactElement {
  return (
    <a href="#open" onClick={(event) => event.preventDefault()}>
      {name}
    </a>
  );
}

/**
 * Links is a page and a window beside it, each with a link. The window holds a
 * field, Subject, too.
 */
function Links(): ReactElement {
  return (
    <main>
      <Still name="In the page" />
      {createPortal(
        <div data-layer="" style={{ position: "fixed", inset: "auto 1rem 1rem auto" }}>
          <input aria-label="Subject" />
          <Still name="In the window" />
        </div>,
        document.body,
      )}
    </main>
  );
}

/**
 * chooseByTap taps More and then the item called name.
 */
async function chooseByTap(name: string): Promise<void> {
  await tap(named("More").element());
  const item = page.getByRole("menuitem", { name });
  await expect.element(item).toBeVisible();
  await tap(item.element());
  await expect.element(item).not.toBeInTheDocument();
}

/**
 * clickByCode clicks link without giving it focus, as Safari does.
 */
function clickByCode(link: Locator): void {
  link.element().dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
}

/**
 * unheard keeps event from the page.
 */
const unheard = (event: Event) => event.stopImmediatePropagation();

/**
 * focusUnheard gives control focus, and the page hears of no focus until the
 * test ends, as when the browser's window is in the background.
 */
function focusUnheard(control: HTMLElement | SVGElement): void {
  for (const type of ["focusin", "focusout"]) {
    window.addEventListener(type, unheard, true);
    onTestFinished(() => window.removeEventListener(type, unheard, true));
  }
  control.focus();
}

/**
 * withholdFocusout keeps focusout from the page until the test ends. Chromium
 * sends one as a control is removed; the standard, Firefox, and WebKit do not
 * (https://html.spec.whatwg.org/multipage/webappapis.html#focus-fixup-rule).
 */
function withholdFocusout(): void {
  window.addEventListener("focusout", stop, true);
  onTestFinished(() => window.removeEventListener("focusout", stop, true));
}

/**
 * stop keeps event from every listener after this one.
 */
function stop(event: Event): void {
  event.stopImmediatePropagation();
}

/**
 * pressOutside presses the dimmed page around the dialog of Dismissed.
 */
async function pressOutside(): Promise<void> {
  await userEvent.click(page.getByTestId("scrim"), { position: { x: 5, y: 5 } });
  await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
}

/**
 * Far is a page whose section has its heading, the section's home, far above
 * its control, a button or a checkbox, which goes once gone, and words far below
 * that, and a layer beside the page with the button Toast while toast. The
 * heading takes no focus while busy. The section scrolls inside itself once
 * boxed, else with the page. The control is in a card of its own once inCard.
 */
function Far({
  control = "button",
  gone = false,
  busy = false,
  toast = false,
  boxed = false,
  inCard = false,
}: {
  control?: "button" | "checkbox";
  gone?: boolean;
  busy?: boolean;
  toast?: boolean;
  boxed?: boolean;
  inCard?: boolean;
}): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  useFocusHome(section, () => (busy ? null : heading.current));
  return (
    <section ref={section} style={boxed ? { height: "100vh", overflow: "auto" } : undefined}>
      <h2 ref={heading} tabIndex={-1}>
        Accounts
      </h2>
      <div style={{ height: "200vh" }} />
      {!gone && control === "button" && !inCard && <button type="button">Check now</button>}
      {inCard && <article>{!gone && <button type="button">Check now</button>}</article>}
      {!gone && control === "checkbox" && (
        <CheckboxField>
          <CheckboxButton>Check now</CheckboxButton>
        </CheckboxField>
      )}
      <div style={{ height: "200vh" }} />
      <p>The end</p>
      {toast && createPortal(<BesidePage name="Toast" />, document.body)}
    </section>
  );
}

/**
 * named returns the button called name.
 */
const named = (name: string) => page.getByRole("button", { name });

/**
 * end returns the last words of Far.
 */
const end = () => page.getByText("The end").element();

/**
 * sightTold resolves once the page's IntersectionObservers have been told what
 * is in sight now, on a busy machine more than two frames later.
 *
 * DESIGN: it asks an observer of its own, since the browser tells all of them
 * in one task
 * (https://www.w3.org/TR/intersection-observer/#notify-intersection-observers-algo).
 * Which one comes first is not said, so it also waits for that task to end.
 */
async function sightTold(): Promise<void> {
  await new Promise<void>((resolve) => {
    const observer = new IntersectionObserver(() => {
      observer.disconnect();
      resolve();
    });
    observer.observe(document.body);
  });
  await twoFrames();
}

/**
 * scrollTo scrolls the page to element, until the page has been told what that
 * puts out of sight.
 */
async function scrollTo(element: Element): Promise<void> {
  element.scrollIntoView({ block: "center" });
  await sightTold();
}

/**
 * HomeOf is a section whose home is the element in it with data-home, beside a
 * button that goes once pressed.
 */
function HomeOf({ children }: { children: ReactElement }): ReactElement {
  const section = useRef<HTMLElement>(null);
  const [pressed, setPressed] = useState(false);
  useFocusHome(section, () => section.current?.querySelector<HTMLElement>("[data-home]") ?? null);
  return (
    <section ref={section}>
      {children}
      {!pressed && <Button onPress={() => setPressed(true)}>Check now</Button>}
    </section>
  );
}

/**
 * Loads is a section whose home is its heading, and its first account once
 * loaded, beside a button that goes once pressed. gone hides it or makes it
 * inert.
 */
function Loads({
  loaded = false,
  gone,
}: {
  loaded?: boolean;
  gone?: "hidden" | "inert" | undefined;
}): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const first = useRef<HTMLButtonElement>(null);
  const [pressed, setPressed] = useState(false);
  useFocusHome(section, () => first.current ?? heading.current);
  return (
    <section ref={section} hidden={gone === "hidden"} inert={gone === "inert"}>
      <h2 ref={heading} tabIndex={-1}>
        Accounts
      </h2>
      {loaded ? (
        <button ref={first} type="button">
          First
        </button>
      ) : (
        <p aria-busy>Loading...</p>
      )}
      {!pressed && <Button onPress={() => setPressed(true)}>Check now</Button>}
    </section>
  );
}

/**
 * Around is Loads, gone or not, in a box whose home is its button Next.
 */
function Around({ gone }: { gone?: "hidden" | "inert" }): ReactElement {
  const box = useRef<HTMLDivElement>(null);
  const next = useRef<HTMLButtonElement>(null);
  useFocusHome(box, () => next.current);
  return (
    <div ref={box}>
      <Loads gone={gone} />
      <button ref={next} type="button">
        Next
      </button>
    </div>
  );
}

const button = () => page.getByRole("button", { name: "Check now" });
const heading = () => page.getByRole("heading", { name: "Accounts" });
const ringed = () => heading().element().matches(":focus-visible");

describe("focus home", () => {
  it("takes focus, with a ring, when the keyboard's press takes the button away", async () => {
    // Given
    await render(<Section />);

    // When
    await userEvent.keyboard("{Tab}{Enter}");

    // Then
    await expect.element(heading()).toHaveFocus();
    expect(ringed()).toBe(true);
    expect(heading()).not.toHaveStyle("outline-style: none");
    const { borderRadius } = getComputedStyle(heading().element());
    // The base rule in styles.css rounds its corners, as a control's.
    expect(Number.parseFloat(borderRadius)).toBeGreaterThan(0);
  });

  it("shows its ring whole when it lay at the edge of a scrolling box", async () => {
    // Given
    await render(
      <div data-testid="box" style={{ height: "6rem", overflow: "auto", padding: "0.5rem" }}>
        <Section />
      </div>,
    );
    await userEvent.keyboard("{Tab}");
    await expect.element(button()).toHaveFocus();
    const box = page.getByTestId("box").element();
    box.scrollTop +=
      heading().element().getBoundingClientRect().top - box.getBoundingClientRect().top;

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(heading()).toHaveFocus();
    expect(focusRingCut(heading().element())).toBeUndefined();
  });

  it("takes focus, with no ring, when a mouse press takes the button away", async () => {
    // Given
    await render(<Section />);

    // When
    await userEvent.click(button());

    // Then
    await expect.element(heading()).toHaveFocus();
    expect(ringed()).toBe(false);
    expect(focusRingCut(heading().element())).toBe("no ring");
  });

  it("takes focus when a reread takes the focused button away", async () => {
    // Given
    const { rerender } = await render(<Section />);
    await userEvent.keyboard("{Tab}");
    await expect.element(button()).toHaveFocus();

    // When
    await rerender(<Section gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
  });

  it("leaves focus in a frame, whose focus the page never hears of", async () => {
    // Given
    const { rerender } = await render(<Section />);
    button().element().focus();
    const frame = page.getByTitle("Message").element();
    if (!(frame instanceof HTMLIFrameElement)) throw new Error("no frame");
    frame.contentWindow?.focus();
    await expect.poll(() => document.activeElement).toBe(frame);

    // When
    await rerender(<Section gone />);

    // Then
    await expect.element(button()).not.toBeInTheDocument();
    expect(document.activeElement).toBe(frame);
  });

  it("takes focus once a dialog closes with what opened it gone, from any depth", async () => {
    // Given
    await render(<Asks />);
    await userEvent.click(named("Remove"));
    await userEvent.click(named("Continue"));
    named("Delete").element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
    await expect.element(heading()).toHaveFocus();
  });

  it("leaves focus to what opened a dialog, though the dialog has a home of its own", async () => {
    // Given
    await render(<Asks />);
    await userEvent.click(named("Remove"));
    named("Keep").element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(named("Remove")).toHaveFocus();
  });

  it("takes focus where the page stops what it hears of focus", async () => {
    // Given
    const { rerender } = await render(<Page />);
    button().element().focus();

    // When
    await rerender(<Page gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
  });

  it("takes focus when a pressed button goes and the browser sends no focusout", async () => {
    // Given
    const { rerender } = await render(<Page />);
    withholdFocusout();
    button().element().focus();
    await userEvent.keyboard("{Enter}");

    // When
    await rerender(<Page gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
  });

  it("gives focus to the home the section has by then, not the one it first had", async () => {
    // Given
    const { rerender } = await render(<Page />);
    button().element().focus();
    await rerender(<Page toFirst />);

    // When
    await rerender(<Page toFirst gone />);

    // Then
    await expect.element(named("First")).toHaveFocus();
  });

  it("leaves focus alone after a press on an empty part that stops its click", async () => {
    // Given
    const { rerender } = await render(<Page />);
    button().element().focus();
    await userEvent.click(page.getByText("Nothing here"));

    // When
    await rerender(<Page gone />);

    // Then
    await expect.element(button()).not.toBeInTheDocument();
    expect(document.activeElement).toBe(document.body);
  });

  it.each(["right", "middle"] as const)(
    "leaves focus alone after a press of the %s button on an empty part",
    async (mouseButton) => {
      // Given
      const { rerender } = await render(<Page />);
      button().element().focus();
      await userEvent.click(page.getByText("Nothing here"), { button: mouseButton });

      // When
      await rerender(<Page gone />);

      // Then
      await expect.element(button()).not.toBeInTheDocument();
      expect(document.activeElement).toBe(document.body);
    },
  );

  it("leaves focus alone after the button let go of it, e.g. by a phone keyboard's Done", async () => {
    // Given
    const { rerender } = await render(<Page />);
    button().element().focus();
    button().element().blur();
    // The page changes only once the browser is done with the key.
    await Promise.resolve();

    // When
    await rerender(<Page gone />);

    // Then
    await expect.element(button()).not.toBeInTheDocument();
    expect(document.activeElement).toBe(document.body);
  });

  it.each(["Star", "Report spam"])(
    "leaves focus to a tapped menu, not to the field left before, once %s is chosen",
    async (name) => {
      // Given
      await render(<Mailbox />);
      await userEvent.click(page.getByRole("textbox", { name: "Subject" }));
      await userEvent.click(page.getByText("Nothing here"));

      // When
      await chooseByTap(name);

      // Then
      // What opened the menu, or its home once it has gone.
      await expect.element(name === "Star" ? named("More") : heading()).toHaveFocus();
    },
  );

  it.each([
    { before: "First", after: "another button" },
    { before: "Check now", after: "a press that let go of it" },
  ])("takes focus when a button goes that took it in the background after $after", async (last) => {
    // Given
    const { rerender } = await render(<Page />);
    named(last.before).element().focus();
    if (last.before === "Check now") await userEvent.click(page.getByText("Nothing here"));
    focusUnheard(button().element());
    await rerender(<Page left />);

    // When
    await rerender(<Page left gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
  });

  it("takes focus when a wider window hides the link, though nothing in the page changes", async () => {
    // Given
    await page.viewport(480, 900);
    await render(<Narrow />);
    const link = page.getByRole("link", { name: "Add", includeHidden: true });
    link.element().focus();
    await expect.element(link).toHaveFocus();

    // When
    await page.viewport(590, 900);

    // Then
    await expect.element(link).not.toBeVisible();
    await expect.element(heading()).toHaveFocus();
  });

  it.each([
    { how: "a press", go: () => userEvent.click(named("Next")) },
    { how: "Tab", go: () => userEvent.keyboard("{Tab}") },
  ])("leaves focus where the member went by $how as the field they left closes", async ({ go }) => {
    // Given
    await render(<Rename />);
    const field = page.getByRole("textbox", { name: "Name" });
    await userEvent.click(field);

    // When
    await go();

    // Then
    await expect.element(field).not.toBeInTheDocument();
    await expect.element(named("Next")).toHaveFocus();
  });

  it("takes focus when the button goes after the member came back to it from such a press", async () => {
    // Given
    const { rerender } = await render(<Page />);
    button().element().focus();
    await userEvent.click(page.getByText("Nothing here"));
    button().element().focus();

    // When
    await rerender(<Page gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
  });

  it("gives focus back to the page as a toast goes, though such a press came in between", async () => {
    // Given
    const { rerender } = await render(<Page toast />);
    named("First").element().focus();
    named("Toast").element().focus();
    await userEvent.click(page.getByText("Nothing here"));
    named("Toast").element().focus();

    // When
    await rerender(<Page />);

    // Then
    await expect.element(named("First")).toHaveFocus();
  });

  it.each([
    { together: false, how: "one after the other" },
    { together: true, how: "at once" },
  ])("leaves focus alone as a toast and a window go $how after such a press", async (they) => {
    // Given
    const { rerender } = await render(<Page floating toast />);
    named("First").element().focus();
    named("Window").element().focus();
    named("Toast").element().focus();
    await userEvent.click(page.getByText("Nothing here"));

    // When
    if (!they.together) await rerender(<Page floating />);
    await rerender(<Page />);

    // Then
    await expect.element(named("Window")).not.toBeInTheDocument();
    expect(document.activeElement).toBe(document.body);
  });

  it.each([
    { first: false, how: "with it" },
    { first: true, how: "before it" },
  ])(
    "leaves focus alone as a toast goes after such a press, the button it was entered from gone $how",
    async ({ first }) => {
      // Given
      const { rerender } = await render(<Page toast />);
      button().element().focus();
      named("Toast").element().focus();
      await userEvent.click(page.getByText("Nothing here"));
      await rerender(<Page toast gone={first} />);

      // When
      await rerender(<Page gone />);

      // Then
      await expect.element(named("Toast")).not.toBeInTheDocument();
      expect(document.activeElement).toBe(document.body);
    },
  );

  it("gives focus back to what opened a menu as a press outside closes it", async () => {
    // Given
    const { rerender } = await render(<Page menu />);
    named("First").element().focus();
    named("Label").element().focus();
    await userEvent.click(page.getByText("Nothing here"));

    // When
    await rerender(<Page />);

    // Then
    await expect.element(named("First")).toHaveFocus();
  });

  it("gives focus back to what opened a menu that closes under a toast the member let go of", async () => {
    // Given
    const { rerender } = await render(<Page menu toast />);
    named("First").element().focus();
    named("Label").element().focus();
    named("Toast").element().focus();
    await userEvent.click(page.getByText("Nothing here"));

    // When
    await rerender(<Page toast />);

    // Then
    await expect.element(named("First")).toHaveFocus();
  });

  it("leaves focus alone as a toast goes that the member let go of after a menu under it closed", async () => {
    // Given
    const { rerender } = await render(<Page menu toast />);
    named("First").element().focus();
    named("Label").element().focus();
    named("Toast").element().focus();
    await rerender(<Page toast />);
    await userEvent.click(page.getByText("Nothing here"));

    // When
    await rerender(<Page />);

    // Then
    await expect.element(named("Toast")).not.toBeInTheDocument();
    expect(document.activeElement).toBe(document.body);
  });

  it("takes focus when a press outside a dialog closes it with what opened it gone", async () => {
    // Given
    const { rerender } = await render(<Dismissed />);
    await userEvent.click(named("Remove"));
    named("Keep").element().focus();
    await rerender(<Dismissed gone />);

    // When
    await pressOutside();

    // Then
    await expect.element(heading()).toHaveFocus();
  });

  it("takes focus when the button goes while the whole page is hidden for a moment", async () => {
    // Given a page hidden as useCovered hides it, which takes the button's focus.
    const { rerender } = await render(<Page />);
    button().element().focus();
    onTestFinished(() => document.body.classList.remove("invisible"));
    document.body.classList.add("invisible");
    await expect.poll(() => document.activeElement).toBe(document.body);
    await rerender(<Page gone />);

    // When
    document.body.classList.remove("invisible");

    // Then
    await expect.element(heading()).toHaveFocus();
  });

  it("never returns focus to a toast the member left for the page", async () => {
    // Given
    const { rerender } = await render(<Page toast />);
    named("First").element().focus();
    named("Toast").element().focus();
    named("Elsewhere").element().focus();

    // When
    await rerender(<Page toast left />);

    // Then
    await expect.element(named("Elsewhere")).not.toBeInTheDocument();
    expect(document.activeElement).toBe(document.body);
  });

  it("leaves the page where the member scrolled it when a control gets focus back", async () => {
    // Given
    const { rerender } = await render(<Page toast />);
    named("First").element().focus();
    named("Toast").element().focus();
    window.scrollTo(0, window.innerHeight * 2);
    const scrolled = window.scrollY;

    // When
    await rerender(<Page />);

    // Then
    await expect.element(named("First")).toHaveFocus();
    expect(window.scrollY).toBe(scrolled);
  });
});

describe("a home far from the control", () => {
  // React Aria draws a checkbox's box in its label, and hides the input, which
  // has the focus.
  const controls = [{ control: "button" }, { control: "checkbox" }] as const;

  it.each(controls)("comes into sight when the $control that went was in sight", async (far) => {
    // Given
    const { rerender } = await render(<Far {...far} />);
    page.getByRole(far.control).element().focus();
    await twoFrames();

    // When
    await rerender(<Far {...far} gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
    await expect.element(heading()).toBeInViewport();
  });

  it.each(controls)("leaves in place what the member left the $control to read", async (far) => {
    // Given
    const { rerender } = await render(<Far {...far} />);
    page.getByRole(far.control).element().focus();
    await scrollTo(end());
    const { top } = end().getBoundingClientRect();

    // When
    await rerender(<Far {...far} gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
    expect(end().getBoundingClientRect().top).toBeCloseTo(top, 0);
  });

  it("comes into sight as a toast closes, the control gone in sight meanwhile", async () => {
    // Given
    const { rerender } = await render(<Far toast />);
    button().element().focus();
    named("Toast").element().focus();
    await twoFrames();
    await rerender(<Far toast gone />);
    await twoFrames();

    // When
    await rerender(<Far gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
    await expect.element(heading()).toBeInViewport();
  });

  it("comes into sight as a toast closes, the control gone and then the card around it", async () => {
    // Given
    const { rerender } = await render(<Far inCard toast />);
    button().element().focus();
    named("Toast").element().focus();
    await twoFrames();
    await rerender(<Far inCard toast gone />);
    await twoFrames();
    await rerender(<Far toast gone />);
    await twoFrames();

    // When
    await rerender(<Far gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
    await expect.element(heading()).toBeInViewport();
  });

  it("comes into sight as a toast closes, the control gone again from elsewhere", async () => {
    // Given
    const { rerender } = await render(<Far toast />);
    const control = button().element();
    control.focus();
    named("Toast").element().focus();
    await twoFrames();
    control.toggleAttribute("hidden", true);
    await twoFrames();
    window.scrollBy(0, 100);
    control.toggleAttribute("hidden", false);
    await twoFrames();
    control.toggleAttribute("hidden", true);
    await twoFrames();

    // When
    await rerender(<Far />);

    // Then
    await expect.element(heading()).toHaveFocus();
    await expect.element(heading()).toBeInViewport();
  });

  it.each([{ boxed: false }, { boxed: true }])(
    "leaves in place what the member read on to in a toast after the control went, boxed $boxed",
    async (far) => {
      // Given
      const { rerender } = await render(<Far {...far} toast />);
      button().element().focus();
      named("Toast").element().focus();
      await twoFrames();
      await rerender(<Far {...far} toast gone />);
      await sightTold();
      await scrollTo(end());
      // Focus that moves on inside the toast changes nothing.
      named("Toast").element().blur();
      named("Toast").element().focus();
      await twoFrames();
      const { top } = end().getBoundingClientRect();

      // When
      await rerender(<Far {...far} gone />);

      // Then
      await expect.element(heading()).toHaveFocus();
      expect(end().getBoundingClientRect().top).toBeCloseTo(top, 0);
    },
  );

  it("comes into sight when the member had scrolled back to the control", async () => {
    // Given
    const { rerender } = await render(<Far />);
    button().element().focus();
    await scrollTo(end());
    await scrollTo(button().element());

    // When
    await rerender(<Far gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
    await expect.element(heading()).toBeInViewport();
  });

  it("comes into sight when the control goes as soon as it has focus again", async () => {
    // Given
    await render(<Far />);
    button().element().focus();
    await scrollTo(end());

    // When
    // Both before the next frame, so nothing has seen the button in sight.
    button().element().blur();
    button().element().focus();
    button().element().toggleAttribute("hidden", true);

    // Then
    await expect.element(heading()).toHaveFocus();
    await expect.element(heading()).toBeInViewport();
  });

  it("comes into sight when the control goes as soon as it is back from having gone", async () => {
    // Given
    await render(<Far toast />);
    const control = button().element();
    control.focus();
    named("Toast").element().focus();
    await twoFrames();
    control.toggleAttribute("hidden", true);
    await twoFrames();

    // When
    // All before the next frame, so nothing has seen the button come back.
    control.toggleAttribute("hidden", false);
    control.scrollIntoView({ block: "start" });
    control.focus();
    control.toggleAttribute("hidden", true);

    // Then
    await expect.element(heading()).toHaveFocus();
    await expect.element(heading()).toBeInViewport();
  });

  it("comes into sight, though it can take focus only a while after the control went", async () => {
    // Given
    const { rerender } = await render(<Far busy />);
    button().element().focus();
    await twoFrames();
    await rerender(<Far busy gone />);
    await twoFrames();
    expect(document.activeElement).toBe(document.body);

    // When
    await rerender(<Far gone />);
    // Any change of the page asks again.
    end().toggleAttribute("data-later", true);

    // Then
    await expect.element(heading()).toHaveFocus();
    await expect.element(heading()).toBeInViewport();
  });
});

describe("a control disabled for a moment", () => {
  it.each([
    ["a button", Page, button],
    ["a text field", Field, () => page.getByRole("textbox", { name: "Name" })],
  ])(
    "gets focus back once enabled, the page where the member scrolled it: %s",
    async (_, Shown, control) => {
      // Given
      const { rerender } = await render(<Shown />);
      await userEvent.click(control());
      window.scrollTo(0, window.innerHeight * 2);
      const scrolled = window.scrollY;
      expect(scrolled).toBeGreaterThan(0);
      await rerender(<Shown waiting />);
      await expect.element(control()).toBeDisabled();
      await expect.poll(() => document.activeElement).toBe(document.body);

      // When
      await rerender(<Shown />);

      // Then
      await expect.element(control()).toHaveFocus();
      expect(window.scrollY).toBe(scrolled);
    },
  );

  it("gives focus to its home when it then goes", async () => {
    // Given
    const { rerender } = await render(<Page />);
    button().element().focus();
    await rerender(<Page waiting />);
    await expect.element(button()).toBeDisabled();

    // When
    await rerender(<Page gone />);

    // Then
    await expect.element(heading()).toHaveFocus();
  });

  it.each([
    { how: "", press: () => userEvent.click(page.getByText("Nothing here")) },
    {
      how: " with the middle button",
      press: () => userEvent.click(page.getByText("Nothing here"), { button: "middle" }),
    },
    {
      how: " with the right button, whose release the browser's menu keeps",
      press: () => rightPress(page.getByText("Nothing here").element()),
    },
  ])(
    "gets no focus back once the member pressed an empty part of the page$how",
    async ({ press }) => {
      // Given
      const { rerender } = await render(<Page />);
      button().element().focus();
      await rerender(<Page waiting />);
      await expect.poll(() => document.activeElement).toBe(document.body);
      await press();

      // When
      await rerender(<Page />);

      // Then
      await expect.element(button()).toBeEnabled();
      expect(document.activeElement).toBe(document.body);
    },
  );

  it("gets no focus back when it let go of it since, e.g. by a phone keyboard's Done", async () => {
    // Given
    const { rerender } = await render(<Page />);
    button().element().focus();
    // For less than a frame, so the browser never took focus from it.
    button().element().toggleAttribute("disabled", true);
    await Promise.resolve();
    button().element().toggleAttribute("disabled", false);
    await expect.element(button()).toHaveFocus();
    button().element().blur();

    // When
    await rerender(<Page left />);

    // Then
    await expect.element(named("Elsewhere")).not.toBeInTheDocument();
    expect(document.activeElement).toBe(document.body);
  });

  it("gets no focus back twice, e.g. after a phone keyboard's Done", async () => {
    // Given
    const { rerender } = await render(<Page />);
    button().element().focus();
    await rerender(<Page waiting />);
    await expect.poll(() => document.activeElement).toBe(document.body);
    await rerender(<Page />);
    await expect.element(button()).toHaveFocus();
    button().element().blur();

    // When
    await rerender(<Page left />);

    // Then
    await expect.element(named("Elsewhere")).not.toBeInTheDocument();
    expect(document.activeElement).toBe(document.body);
  });

  it("gets focus back once enabled when a press outside closed the dialog it opened", async () => {
    // Given
    const { rerender } = await render(<Dismissed />);
    await userEvent.click(named("Remove"));
    named("Keep").element().focus();
    await rerender(<Dismissed waiting />);
    await pressOutside();

    // When
    await rerender(<Dismissed />);

    // Then
    await expect.element(named("Remove")).toHaveFocus();
  });

  it("gets no focus back when the member let go of a toast entered from it", async () => {
    // Given
    const { rerender } = await render(<Page toast />);
    button().element().focus();
    named("Toast").element().focus();
    await userEvent.click(page.getByText("Nothing here"));
    await rerender(<Page toast waiting />);
    await rerender(<Page waiting />);

    // When
    await rerender(<Page />);

    // Then
    await expect.element(button()).toBeEnabled();
    expect(document.activeElement).toBe(document.body);
  });

  it("gets no focus back once the member let go of it while it waited", async () => {
    // Given
    const { rerender } = await render(<Dismissed />);
    await userEvent.click(named("Remove"));
    named("Keep").element().focus();
    await rerender(<Dismissed waiting />);
    await pressOutside();
    await userEvent.click(document.documentElement, { position: { x: 5, y: 400 }, force: true });

    // When
    await rerender(<Dismissed />);

    // Then
    await expect.element(named("Remove")).toBeEnabled();
    await twoFrames();
    expect(document.activeElement).toBe(document.body);
  });
});

describe("a clicked link that the browser gives no focus", () => {
  it("has focus beside the page, without a ring, though the member was typing", async () => {
    // Given
    await render(<Links />);
    await userEvent.type(page.getByLabelText("Subject"), "Q4");
    const link = page.getByRole("link", { name: "In the window" });

    // When
    clickByCode(link);

    // Then
    await expect.element(link).toHaveFocus();
    expect(focusRingCut(link.element())).toBe("no ring");
  });

  it("has focus in the page too", async () => {
    // Given
    await render(<Links />);
    await userEvent.type(page.getByLabelText("Subject"), "Q4");
    const link = page.getByRole("link", { name: "In the page" });

    // When
    clickByCode(link);

    // Then
    await expect.element(link).toHaveFocus();
  });

  it("has focus without a scroll, though half out of sight", async () => {
    // Given
    await render(
      <div data-testid="scroller" className="h-20 overflow-auto">
        <p className="h-15">Above</p>
        <a href="/elsewhere" className="block h-20" onClick={(event) => event.preventDefault()}>
          Elsewhere
        </a>
      </div>,
    );
    const link = page.getByRole("link", { name: "Elsewhere" });

    // When
    clickByCode(link);

    // Then
    await expect.element(link).toHaveFocus();
    expect(page.getByTestId("scroller").element().scrollTop).toBe(0);
  });
});

describe("a home in a browser that rings unless told", () => {
  it.each([
    [
      "a heading",
      <h2 key="home" data-home="" tabIndex={-1}>
        Accounts
      </h2>,
    ],
    ["a checkbox", <input key="home" data-home="" type="checkbox" aria-label="Home" />],
    ["a radio button", <input key="home" data-home="" type="radio" aria-label="Home" />],
  ])("takes focus with no ring after a click: %s", async (_, home) => {
    // Given
    ringUnlessTold();
    await render(<HomeOf>{home}</HomeOf>);

    // When
    await userEvent.click(button());

    // Then
    await expect.element(button()).not.toBeInTheDocument();
    const element = document.querySelector("[data-home]");
    expect(document.activeElement).toBe(element);
    expect(element?.matches(":focus-visible")).toBe(false);
  });

  // Told not to, every browser would hide that a field has focus.
  it.each([
    ["an input", <input key="home" data-home="" aria-label="Home" />],
    ["a text area", <textarea key="home" data-home="" aria-label="Home" />],
    ["one edited in place", <div key="home" data-home="" contentEditable />],
  ])("shows after a click too that a text field has focus: %s", async (_, home) => {
    // Given
    ringUnlessTold();
    await render(<HomeOf>{home}</HomeOf>);

    // When
    await userEvent.click(button());

    // Then
    await expect.element(button()).not.toBeInTheDocument();
    const element = document.querySelector("[data-home]");
    expect(document.activeElement).toBe(element);
    expect(element?.matches(":focus-visible")).toBe(true);
  });

  it.each([
    ["no ring after a click", () => userEvent.click(button()), false],
    ["a ring after a key", () => userEvent.keyboard("{Tab}{Enter}"), true],
  ])("takes focus from the one that stood in for it with %s", async (_, press, ring) => {
    // Given
    ringUnlessTold();
    const { rerender } = await render(<Loads />);
    await press();
    await expect.element(heading()).toHaveFocus();

    // When
    await rerender(<Loads loaded />);

    // Then
    const first = page.getByRole("button", { name: "First" });
    await expect.element(first).toHaveFocus();
    expect(first.element().matches(":focus-visible")).toBe(ring);
  });
});

/**
 * Loading is a tall region whose home is First home, or, once loaded, Next home
 * at its top. The page stays as either takes focus, e.g. once Go is gone.
 */
function Loading({ gone, loaded }: { gone: boolean; loaded: boolean }): ReactElement {
  const region = useRef<HTMLDivElement>(null);
  const first = useRef<HTMLHeadingElement>(null);
  const next = useRef<HTMLHeadingElement>(null);
  useFocusHome(region, () => next.current ?? first.current, { preventScroll: true });
  return (
    <div ref={region} style={{ position: "relative" }}>
      {loaded && (
        <h2 ref={next} tabIndex={-1} style={{ position: "absolute", top: 0 }}>
          Next home
        </h2>
      )}
      <div style={{ height: 3000 }} />
      <h2 ref={first} tabIndex={-1}>
        First home
      </h2>
      {!gone && <button type="button">Go</button>}
      {!loaded && <p aria-busy="true">Loading</p>}
      <div style={{ height: 3000 }} />
    </div>
  );
}

describe("hasGoneOn", () => {
  it.each([
    {
      on: "a button",
      role: "button",
      element: <button type="button">There</button>,
      told: true,
    },
    { on: "a link", role: "link", element: <a href="#there">There</a>, told: true },
    { on: "a text field", role: "textbox", element: <input aria-label="There" />, told: true },
    {
      on: "a title that code gave focus",
      role: "heading",
      element: <h1 tabIndex={-1}>There</h1>,
      told: false,
    },
  ] as const)("tells $told of $on with focus", async ({ role, element, told }) => {
    // Given
    await render(element);

    // When
    page.getByRole(role, { name: "There" }).element().focus();

    // Then
    expect(document.activeElement).not.toBe(document.body);
    expect(hasGoneOn()).toBe(told);
  });

  it("tells false while nothing has focus", async () => {
    // When
    await render(<button type="button">There</button>);

    // Then
    expect(document.activeElement).toBe(document.body);
    expect(hasGoneOn()).toBe(false);
  });
});

describe("a home that stands in for what still loads", () => {
  it("leaves the page where it is as the next home comes, where the region asks that", async () => {
    // Given
    const { rerender } = await render(<Loading gone={false} loaded={false} />);
    await userEvent.click(page.getByRole("button", { name: "Go" }));
    const before = window.scrollY;
    await rerender(<Loading gone loaded={false} />);
    await expect.element(page.getByText("First home")).toHaveFocus();

    // When
    await rerender(<Loading gone loaded />);

    // Then
    await expect.element(page.getByText("Next home")).toHaveFocus();
    expect(window.scrollY).toBe(before);
  });

  it.each(["hidden", "inert"] as const)(
    "gives focus to the home around it as its section is %s",
    async (gone) => {
      // Given
      const { rerender } = await render(<Around />);
      await userEvent.click(button());
      await expect.element(heading()).toHaveFocus();

      // When
      await rerender(<Around gone={gone} />);

      // Then: at once, not only as the browser draws and takes focus itself.
      expect(document.activeElement).toBe(page.getByRole("button", { name: "Next" }).element());
    },
  );
});
