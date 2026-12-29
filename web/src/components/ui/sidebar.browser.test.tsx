import { useState } from "react";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { InboxIcon, PlusIcon } from "lucide-react";
import { useLayout } from "@/hooks/use-layout";
import { shortcutModifier } from "@/lib/shortcut";
import { fakeClock } from "@/test/clock";
import { edgeFade } from "@/test/edge-fade";
import { shortcutHeld } from "@/test/shortcut";
import { drawerSize, fullSize, phoneSize, railSize } from "@/test/viewport";
import { AlertDialog, AlertDialogCancel, AlertDialogTitle } from "./alert-dialog";
import { Button } from "./button";
import { DropdownMenu, DropdownMenuItem, DropdownMenuTrigger } from "./dropdown-menu";
import { Popover, PopoverTrigger } from "./popover";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupAction,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInput,
  SidebarInset,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  SidebarProvider,
  SidebarTrigger,
  useSidebar,
} from "./sidebar";
import { showError, Toaster } from "./toast";
import { restMs } from "./tooltip";

/**
 * Frame is a sidebar named Mail beside some content: a trigger and a text
 * field. The sidebar's header has a wordmark the rail hides. Its owner
 * holds the full layout's open state, as the app's frame does, starting
 * from open.
 */
function Frame({ open: initial = true }: { open?: boolean }) {
  const [open, setOpen] = useState(initial);
  return (
    <SidebarProvider open={open} onOpenChange={setOpen}>
      <Sidebar label="Mail">
        <SidebarHeader className="flex-row items-center justify-between">
          <a href="#top" className="group-data-[collapsible=icon]:hidden">
            amplop
          </a>
          <SidebarTrigger />
        </SidebarHeader>
        <SidebarContent>
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton tooltip="Inbox" href="#inbox" isActive>
                <InboxIcon aria-hidden="true" />
                <span>Inbox</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
          <SidebarGroup>
            <SidebarGroupLabel>This amplop</SidebarGroupLabel>
            <SidebarMenu>
              <SidebarMenuItem>
                <SidebarMenuButton tooltip="Members" detail="2 members, 1 invited.">
                  <InboxIcon aria-hidden="true" />
                  <span>Members</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
            </SidebarMenu>
          </SidebarGroup>
        </SidebarContent>
        <SidebarFooter>
          <PopoverTrigger>
            <Button variant="ghost">Member menu</Button>
            <Popover aria-label="Member menu">
              <Button variant="ghost">Settings</Button>
            </Popover>
          </PopoverTrigger>
        </SidebarFooter>
      </Sidebar>
      <SidebarInset>
        <SidebarTrigger />
        <p>The list</p>
        <input aria-label="Search mail" />
      </SidebarInset>
    </SidebarProvider>
  );
}

/**
 * TopBar holds a drawer button only where the sidebar is a drawer, as the
 * app's frame does, so the button that opened the drawer can go away.
 */
function TopBar() {
  const { isDrawer } = useSidebar();
  return isDrawer ? <SidebarTrigger /> : null;
}

/**
 * PickingFrame is a sidebar named Mail beside a page with a part drawn only on
 * a phone. The page's own bar comes before the drawer's button, and hides it
 * while alone, as mail's picking bar does.
 */
function PickingFrame({ alone }: { alone: boolean }) {
  return (
    <SidebarProvider open onOpenChange={() => {}}>
      <Sidebar label="Mail">
        <SidebarHeader />
      </Sidebar>
      <SidebarInset>
        <Button>Stop picking</Button>
        <SidebarTrigger className={alone ? "hidden" : ""} />
        <PhoneOnly />
      </SidebarInset>
    </SidebarProvider>
  );
}

/**
 * PhoneOnly is a part of the page drawn only on a phone, as one pane of
 * mail's two is.
 */
function PhoneOnly() {
  return useLayout() === "phone" ? <Button>Phone only</Button> : null;
}

/**
 * TopBarFrame is a sidebar named Mail whose drawer the top bar opens, beside
 * a button in the page.
 */
function TopBarFrame() {
  const [open, setOpen] = useState(true);
  return (
    <SidebarProvider open={open} onOpenChange={setOpen}>
      <Sidebar label="Mail">
        <SidebarHeader className="flex-row items-center justify-between">
          <a href="#top" className="group-data-[collapsible=icon]:hidden">
            amplop
          </a>
          <SidebarTrigger />
        </SidebarHeader>
        <SidebarContent>
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton tooltip="Inbox" href="#inbox">
                <InboxIcon aria-hidden="true" />
                <span>Inbox</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
        </SidebarContent>
      </Sidebar>
      <SidebarInset>
        <TopBar />
        <Button>Elsewhere</Button>
      </SidebarInset>
    </SidebarProvider>
  );
}

/**
 * sidebarButton is the open or collapsed sidebar's own trigger, named name.
 */
function sidebarButton(name: string) {
  return page.getByRole("navigation", { name: "Mail" }).getByRole("button", { name });
}

/**
 * The sidebar's state: "expanded" or "collapsed".
 */
function state(): string | null {
  return document.querySelector("[data-slot=sidebar]")?.getAttribute("data-state") ?? null;
}

/**
 * The width the sidebar's navigation takes on screen.
 */
function navWidth(): number {
  return page.getByRole("navigation", { name: "Mail" }).element().getBoundingClientRect().width;
}

/**
 * endFades ends at once any colour fade of element (150 ms in the app), so
 * the style read next is the one that stays.
 */
function endFades(element: Element): void {
  for (const fade of element.getAnimations()) fade.finish();
}

/**
 * hoverSettled waits until the pointer is over element, and ends the fade
 * that began there.
 */
async function hoverSettled(element: Element): Promise<void> {
  await expect.poll(() => element.matches(":hover")).toBe(true);
  endFades(element);
}

/**
 * restSettled waits until the pointer is off element, and ends the fade that
 * began there.
 */
async function restSettled(element: Element): Promise<void> {
  await expect.poll(() => element.matches(":hover")).toBe(false);
  endFades(element);
}

/**
 * frame lets React render what a native event changed.
 */
function frame(): Promise<void> {
  return new Promise((resolve) =>
    requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
  );
}

/**
 * press sends a keydown as the browser would, without Playwright's
 * keyboard, which always sends B as "b" on the KeyB key.
 */
function press(init: KeyboardEventInit) {
  document.body.dispatchEvent(
    new KeyboardEvent("keydown", { bubbles: true, cancelable: true, ...init }),
  );
}

/**
 * sheet is the drawer the sidebar opens in.
 */
function sheet() {
  return page.getByRole("dialog", { name: "Mail" });
}

/**
 * opened waits until drawer is on screen and React Aria has finished
 * showing it, which can take two frames after it mounts.
 * NOTE: closed sooner, the drawer can stay on screen for good, unseen (React
 * Aria 3.54, adobe/react-spectrum#10772); no person closes it that fast.
 * This wait can go with the first release that has
 * adobe/react-spectrum#10783.
 */
async function opened(drawer = sheet()): Promise<void> {
  await expect.element(drawer).toBeVisible();
  await frame();
}

/**
 * expandButton is the sidebar's own trigger while it is collapsed.
 */
function expandButton() {
  return page
    .getByRole("navigation", { name: "Mail" })
    .getByRole("button", { name: "Expand sidebar" });
}

/**
 * LabelsFrame is an open sidebar whose header filters its labels and whose
 * Labels group has an action to add one.
 */
function LabelsFrame() {
  const [open, setOpen] = useState(true);
  return (
    <SidebarProvider open={open} onOpenChange={setOpen}>
      <Sidebar label="Mail">
        <SidebarHeader>
          <SidebarInput aria-label="Filter labels" />
        </SidebarHeader>
        <SidebarContent>
          <SidebarGroup>
            <SidebarGroupLabel>Labels</SidebarGroupLabel>
            <SidebarGroupAction aria-label="Add label">
              <PlusIcon aria-hidden="true" />
            </SidebarGroupAction>
          </SidebarGroup>
        </SidebarContent>
      </Sidebar>
    </SidebarProvider>
  );
}

describe("Sidebar", () => {
  it("collapses to the rail and back with Ctrl+B in a wide window", async () => {
    await render(<Frame />);
    await expect.element(page.getByRole("navigation", { name: "Mail" })).toBeVisible();
    const wide = navWidth();

    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");
    expect(state()).toBe("collapsed");
    await expect.poll(navWidth).toBeLessThan(wide);
    await expect.element(expandButton()).toBeInTheDocument();

    // Caps Lock gives "B"; the key, not the letter, counts.
    await userEvent.keyboard("{ControlOrMeta>}{Shift>}{/Shift}B{/ControlOrMeta}");
    expect(state()).toBe("expanded");
  });

  it("follows the key in a non-Latin layout, the letter in a Latin one", async () => {
    await render(<Frame />);
    // Cyrillic: the B key types "и".
    press({ key: "и", code: "KeyB", ...shortcutHeld });
    await frame();
    expect(state()).toBe("collapsed");
    press({ key: "и", code: "KeyB", ...shortcutHeld });
    await frame();
    expect(state()).toBe("expanded");

    // Dvorak: the B key types "x", where Ctrl+X is cut, and "b" is on the
    // N key.
    press({ key: "x", code: "KeyB", ...shortcutHeld });
    await frame();
    expect(state()).toBe("expanded");
    press({ key: "b", code: "KeyN", ...shortcutHeld });
    await frame();
    expect(state()).toBe("collapsed");
  });

  it("keeps focus in the sidebar when the rail hides the focused part", async () => {
    await render(<Frame />);
    const wordmark = page.getByRole("link", { name: "amplop" });
    wordmark.element().focus();
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");
    expect(state()).toBe("collapsed");
    await expect.element(expandButton()).toHaveFocus();
  });

  it("has no breakpoint class, which a member's larger text would move", async () => {
    // A breakpoint in rem follows the browser's default font size, which
    // the layout's px queries do not; a member with a larger font would
    // be left without navigation.
    await page.viewport(railSize.width, railSize.height);
    await render(<Frame />);
    // The classes are the rule here: no window or font size a test can
    // set shows that a breakpoint class is absent at every other one.
    for (const element of document.querySelectorAll("[data-slot^=sidebar]")) {
      expect(element.className).not.toMatch(/\b(sm|md|lg|xl|2xl):/);
    }
  });

  it("toggles with Ctrl+B while the member types, whose text and focus stay", async () => {
    // Given
    await render(<Frame />);
    const field = page.getByRole("textbox", { name: "Search mail" });
    await userEvent.type(field, "lunch");

    // When
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");

    // Then
    await expect.poll(state).toBe("collapsed");
    await expect.element(field).toHaveValue("lunch");
    await expect.element(field).toHaveFocus();
  });

  it("leaves Ctrl+Shift+B alone", async () => {
    // Given
    await render(<Frame />);
    await userEvent.click(page.getByText("The list"));

    // When
    await userEvent.keyboard("{ControlOrMeta>}{Shift>}b{/Shift}{/ControlOrMeta}");

    // Then
    await frame();
    expect(state()).toBe("expanded");
  });

  it("expands the rail into the drawer, over the content, in the rail layout", async () => {
    await page.viewport(railSize.width, railSize.height);
    await render(<Frame />);
    // The member's open choice is for the full layout; this one shows the rail.
    expect(state()).toBe("collapsed");
    const rail = navWidth();

    await userEvent.click(expandButton());
    await expect.element(sheet()).toBeVisible();
    // Open in the drawer, the items show their names, not a rail's icons.
    await expect.element(sheet().getByText("Members")).toBeVisible();
    // The content keeps its place: only the rail's room is reserved.
    // The room the sidebar reserves beside the content has no role.
    const gap = document.querySelector("[data-slot=sidebar-gap]");
    await expect.poll(() => gap?.getBoundingClientRect().width).toBe(rail);

    // It collapses back with its own button, Escape, or a press beside it.
    await userEvent.click(sheet().getByRole("button", { name: "Collapse sidebar" }));
    await expect.element(sheet()).not.toBeInTheDocument();
    await userEvent.click(expandButton());
    await opened();
    await userEvent.keyboard("{Escape}");
    await expect.element(sheet()).not.toBeInTheDocument();
    await userEvent.click(expandButton());
    await opened();
    const scrim = document.querySelector("[data-slot=sheet-overlay]");
    if (!scrim) throw new Error("no scrim");
    await userEvent.click(page.elementLocator(scrim), { position: { x: 700, y: 400 } });
    await expect.element(sheet()).not.toBeInTheDocument();
  });

  it("opens and closes the rail's drawer with Ctrl+B, focus in it", async () => {
    await page.viewport(railSize.width, railSize.height);
    await render(<Frame />);
    await userEvent.click(page.getByText("The list"));
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");
    await opened();
    await expect.element(sheet()).toContainFocus();
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");
    await expect.element(sheet()).not.toBeInTheDocument();

    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");
    await opened();
    await userEvent.keyboard("{Escape}");
    await expect.element(sheet()).not.toBeInTheDocument();
  });

  it("leaves the drawer to Escape in its own popover", async () => {
    await page.viewport(railSize.width, railSize.height);
    await render(<Frame />);
    await userEvent.click(expandButton());
    await userEvent.click(sheet().getByRole("button", { name: "Member menu" }));
    const popover = page.getByRole("dialog", { name: "Member menu" });
    await expect.element(popover).toBeVisible();
    await userEvent.keyboard("{Escape}");
    await expect.element(popover).not.toBeInTheDocument();
    await expect.element(sheet()).toBeVisible();
  });

  it("keeps the drawer, and a popover open from it, on Ctrl+B", async () => {
    // Given
    await page.viewport(railSize.width, railSize.height);
    await render(<Frame />);
    await userEvent.click(expandButton());
    await opened();
    await userEvent.click(sheet().getByRole("button", { name: "Member menu" }));
    const popover = page.getByRole("dialog", { name: "Member menu" });
    await expect.element(popover).toBeVisible();

    // When
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");

    // Then
    await frame();
    await expect.element(popover).toBeVisible();
    // The popover hides the drawer from the accessibility tree, and one that
    // closes stays in the page until its animation ends.
    expect(document.querySelector("[data-sidebar=drawer]")).not.toBeNull();
    expect(document.querySelector("[data-exiting]")).toBeNull();
  });

  it("does nothing with Ctrl+B in an open popover, nor lets the browser", async () => {
    // Given
    await render(<Frame />);
    await userEvent.click(page.getByRole("button", { name: "Member menu" }));
    await expect.element(page.getByRole("dialog", { name: "Member menu" })).toBeVisible();
    const left: boolean[] = [];
    const hear = (event: KeyboardEvent) => {
      if (event.code === "KeyB") left.push(!event.defaultPrevented);
    };
    window.addEventListener("keydown", hear);

    // When
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");

    // Then
    window.removeEventListener("keydown", hear);
    await frame();
    expect(state()).toBe("expanded");
    expect(left).toEqual([false]);
  });

  it.each([
    {
      overlay: "confirmation",
      role: "alertdialog",
      shown: (
        <AlertDialog isOpen>
          <AlertDialogTitle>Disconnect Studio?</AlertDialogTitle>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
        </AlertDialog>
      ),
    },
    {
      overlay: "menu",
      role: "menu",
      shown: (
        <DropdownMenuTrigger isOpen>
          <Button>More</Button>
          <DropdownMenu>
            <DropdownMenuItem>Report spam</DropdownMenuItem>
          </DropdownMenu>
        </DropdownMenuTrigger>
      ),
    },
  ] as const)("does nothing with Ctrl+B while a $overlay is open", async ({ role, shown }) => {
    // Given
    await render(
      <>
        <Frame />
        {shown}
      </>,
    );
    await expect.element(page.getByRole(role)).toBeVisible();

    // When
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");

    // Then
    await frame();
    expect(state()).toBe("expanded");
  });

  it("toggles with Ctrl+B from an error toast, which is no open dialog", async () => {
    // Given
    await render(
      <>
        <Frame />
        <Toaster />
      </>,
    );
    showError("Couldn't archive the conversation");
    const close = page.getByRole("alertdialog").getByRole("button", { name: "Close" });
    await expect.element(close).toBeVisible();
    close.element().focus();

    // When
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");

    // Then
    await expect.poll(state).toBe("collapsed");
  });

  it("does nothing with Ctrl+B from an error toast over an open popover", async () => {
    // Given
    await render(
      <>
        <Frame />
        <Toaster />
      </>,
    );
    showError("Couldn't archive the conversation");
    await userEvent.click(page.getByRole("button", { name: "Member menu" }));
    const popover = page.getByRole("dialog", { name: "Member menu" });
    await expect.element(popover).toBeVisible();
    await userEvent.click(page.getByText("Couldn't archive the conversation"));
    const toast = page.getByRole("alertdialog").element();
    await expect.element(toast).toContainFocus();

    // When
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");

    // Then
    await frame();
    expect(state()).toBe("expanded");
    await expect.element(popover).toBeVisible();
  });

  it("closes the rail's drawer when the window leaves the rail layout and returns", async () => {
    await page.viewport(railSize.width, railSize.height);
    await render(<Frame />);
    await userEvent.click(expandButton());
    await opened();
    await expect.element(sheet()).toContainFocus();
    await page.viewport(fullSize.width, fullSize.height);
    await expect.element(sheet()).not.toBeInTheDocument();
    // Focus was in the drawer: React Aria gives it back to the button that
    // opened it, which the wide layout keeps.
    await expect
      .element(
        page
          .getByRole("navigation", { name: "Mail" })
          .getByRole("button", { name: "Collapse sidebar" }),
      )
      .toHaveFocus();
    await page.viewport(railSize.width, railSize.height);
    await frame();
    await expect.element(sheet()).not.toBeInTheDocument();
    expect(state()).toBe("collapsed");
  });

  it("is a drawer in a narrow window that stays closed after the window changes", async () => {
    await page.viewport(drawerSize.width, drawerSize.height);
    await render(<Frame />);
    await expect.element(page.getByRole("navigation", { name: "Mail" })).not.toBeInTheDocument();

    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    const drawer = page.getByRole("dialog", { name: "Mail" });
    await expect.element(drawer).toBeVisible();
    await expect.element(drawer.getByRole("navigation", { name: "Mail" })).toBeVisible();
    const panel = document.querySelector("[data-slot=sheet-content]");
    // It leaves part of the window free, where a press closes it.
    await expect.poll(() => panel?.getBoundingClientRect().width).toBeLessThan(window.innerWidth);

    // The phone shows the same drawer, so it stays open.
    await page.viewport(phoneSize.width, phoneSize.height);
    await expect.element(drawer).toBeVisible();
    // The drawer opens with its own button under the pointer, whose
    // tooltip a first Escape would close; wait until it has gone.
    await userEvent.hover(drawer.getByRole("link", { name: "Inbox" }));
    await expect.element(page.getByRole("tooltip")).not.toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    await expect.element(drawer).not.toBeInTheDocument();

    // A press on the scrim beside it closes it too.
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    await opened(drawer);
    const scrim = document.querySelector("[data-slot=sheet-overlay]");
    if (!scrim) throw new Error("no scrim");
    await userEvent.click(page.elementLocator(scrim), { position: { x: 360, y: 400 } });
    await expect.element(drawer).not.toBeInTheDocument();

    await page.viewport(drawerSize.width, drawerSize.height);
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    await opened(drawer);
    await page.viewport(fullSize.width, fullSize.height);
    await expect.element(drawer).not.toBeInTheDocument();
    await page.viewport(drawerSize.width, drawerSize.height);
    await expect.element(page.getByRole("button", { name: "Open sidebar" })).toBeVisible();
    await expect.element(drawer).not.toBeInTheDocument();
  });

  it("marks the open item with a bar and aria-current, not bold, which means unread", async () => {
    await render(<Frame />);
    const link = page.getByRole("link", { name: "Inbox" });
    await expect.element(link).toHaveAttribute("aria-current", "page");
    const inbox = link.element();
    const bar = getComputedStyle(inbox, "::before");
    expect(bar.content).not.toBe("none");
    expect(Number.parseFloat(bar.width)).toBeGreaterThan(0);
    const other = page.getByRole("button", { name: "Members" }).element();
    expect(Number(getComputedStyle(inbox).fontWeight)).toBeLessThanOrEqual(
      Number(getComputedStyle(other).fontWeight),
    );
    // Its tint stays while hovered.
    await userEvent.unhover(link);
    await restSettled(inbox);
    const tint = getComputedStyle(inbox).backgroundColor;
    await userEvent.hover(link);
    await hoverSettled(inbox);
    expect(getComputedStyle(inbox).backgroundColor).toBe(tint);
  });

  it("marks the current one of a set that is not a page with the bar alone", async () => {
    await render(
      <SidebarProvider open onOpenChange={() => {}}>
        <Sidebar label="Mail">
          <SidebarContent>
            <SidebarMenu>
              <SidebarMenuItem>
                <SidebarMenuButton href="#inbox" isActive>
                  <span>Inbox</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
              <SidebarMenuItem>
                <SidebarMenuButton href="#work" isActive current="true">
                  <span>Work</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
            </SidebarMenu>
          </SidebarContent>
        </Sidebar>
      </SidebarProvider>,
    );
    const work = page.getByRole("link", { name: "Work" });
    await expect.element(work).toHaveAttribute("aria-current", "true");

    // The bar is drawn, in the text colour: the scope's one mark.
    const bar = getComputedStyle(work.element(), "::before");
    expect(Number.parseFloat(bar.width)).toBeGreaterThan(0);
    expect(bar.content).not.toBe("none");
    expect(bar.backgroundColor).toBe(getComputedStyle(work.element()).color);
    expect(work).toHaveStyle("background-color: transparent");
    // The page keeps its tint, so it stands out from its scope.
    const inbox = page.getByRole("link", { name: "Inbox" }).element();
    expect(inbox).not.toHaveStyle("background-color: transparent");
  });

  it("keeps a nested open item's tint while hovered", async () => {
    await render(
      <SidebarProvider open onOpenChange={() => {}}>
        <Sidebar label="Mail">
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuSub>
                <SidebarMenuSubItem>
                  <SidebarMenuSubButton href="#work" isActive>
                    <span>Work</span>
                  </SidebarMenuSubButton>
                </SidebarMenuSubItem>
              </SidebarMenuSub>
            </SidebarMenuItem>
          </SidebarMenu>
        </Sidebar>
      </SidebarProvider>,
    );
    const link = page.getByRole("link", { name: "Work" });
    await userEvent.unhover(link);
    await restSettled(link.element());
    const tint = getComputedStyle(link.element()).backgroundColor;
    await userEvent.hover(link);
    await hoverSettled(link.element());
    expect(getComputedStyle(link.element()).backgroundColor).toBe(tint);
  });

  it("cuts a long name short before its count, which keeps its width", async () => {
    await render(
      <SidebarProvider open onOpenChange={() => {}}>
        <Sidebar label="Mail">
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton href="#studio">
                <InboxIcon aria-hidden="true" />
                <span>studio.team.accounts@amplop-example.org</span>
                <SidebarMenuBadge>1,204</SidebarMenuBadge>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
        </Sidebar>
      </SidebarProvider>,
    );
    const link = page.getByRole("link", { name: /studio/ }).element();
    const name = link.querySelector("span:not([data-slot])");
    const count = link.querySelector("[data-slot=sidebar-menu-badge]");
    if (!name || !count) throw new Error("no name or count");
    const shown = page.elementLocator(name);
    await expect.element(shown).toBeCutOff();
    await expect.element(shown).toBeLeftOf(count);
  });

  it("names each icon in a tooltip on the rail", async () => {
    const clock = fakeClock();
    await render(<Frame />);
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");
    await userEvent.hover(page.getByRole("button", { name: "Members" }));
    await clock.advance(restMs);
    await expect.element(page.getByRole("tooltip")).toHaveTextContent("Members");
  });

  it("ends a group's label with its action, which the rail hides", async () => {
    await render(<LabelsFrame />);
    const action = page.getByRole("button", { name: "Add label" }).element();
    const label = page.getByText("Labels");
    await expect.element(action).toLineUpWith(label, "middle");
    await expect.element(action).toLineUpWith(label, "right");

    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");
    expect(action.checkVisibility()).toBe(false);
  });

  it("keeps a group's items in place on the rail, its label a line", async () => {
    await render(<Frame />);
    const members = page.getByRole("button", { name: "Members" }).element();
    const before = members.getBoundingClientRect().top;

    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");
    await expect.poll(() => members.getBoundingClientRect().top).toBe(before);
    await expect.element(members).toBeVisible();
    const label = page.getByText("This amplop");
    await expect.element(label).not.toBeVisible();
    const line = getComputedStyle(label.element(), "::before");
    expect(line.visibility).toBe("visible");
    expect(Number.parseFloat(line.height)).toBeGreaterThan(0);
  });

  it("names the shortcut in the trigger's tooltip", async () => {
    await render(<Frame />);
    // The keyboard reaches the trigger after the wordmark; focus opens its
    // tooltip.
    await userEvent.keyboard("{Tab}{Tab}");
    await expect
      .poll(() => page.getByRole("tooltip").query()?.textContent)
      .toBe(`Collapse sidebar (${shortcutModifier()}+B)`);
  });

  it("stops scrolling at the drawer's end, so the page behind stays still", async () => {
    // React Aria's iOS rule for this is a <style>, which the
    // Content-Security-Policy blocks; the sidebar's own class stands in.
    await page.viewport(phoneSize.width, phoneSize.height);
    await render(<Frame />);
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    const content = document.querySelector("[data-slot=sidebar-content]");
    if (!content) throw new Error("no sidebar content");
    expect(content).toHaveStyle("overscroll-behavior-y: contain");
  });

  it("fades at each edge that hides more of it", async () => {
    // Given: a window too low for the sidebar's items.
    await page.viewport(fullSize.width, 200);
    await render(<Frame />);
    const content = document.querySelector("[data-slot=sidebar-content]");
    if (!content) throw new Error("the sidebar has no content");
    expect(content.scrollHeight).toBeGreaterThan(content.clientHeight);
    await expect.poll(() => edgeFade(content).bottom).toBeGreaterThan(0);
    expect(edgeFade(content).top).toBe(0);

    // When
    content.scrollTo(0, content.scrollHeight);

    // Then
    await expect.poll(() => edgeFade(content).top).toBeGreaterThan(0);
    expect(edgeFade(content).bottom).toBe(0);
  });

  it("keeps no fade once all of it fits after a scroll to its end", async () => {
    // Given
    await page.viewport(fullSize.width, 200);
    await render(<Frame />);
    const content = document.querySelector("[data-slot=sidebar-content]");
    if (!content) throw new Error("the sidebar has no content");
    content.scrollTo(0, content.scrollHeight);
    await expect.poll(() => edgeFade(content).top).toBeGreaterThan(0);

    // When: the window grows in one jump, e.g. to full screen.
    await page.viewport(fullSize.width, fullSize.height);

    // Then
    await expect.poll(() => content.scrollHeight).toBe(content.clientHeight);
    await expect.poll(() => edgeFade(content)).toEqual({ top: 0, bottom: 0 });
  });

  it("closes the drawer when the window moves it, focus on the sidebar's button shown now", async () => {
    await page.viewport(drawerSize.width, drawerSize.height);
    await render(<TopBarFrame />);
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    await opened();
    await page.viewport(fullSize.width, fullSize.height);
    await expect.element(sheet()).not.toBeInTheDocument();
    await expect.element(sidebarButton("Collapse sidebar")).toHaveFocus();

    await page.viewport(drawerSize.width, drawerSize.height);
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    await opened();
    // The rail shows the drawer beside it, not alone, so it closes too.
    await page.viewport(railSize.width, railSize.height);
    await expect.element(sheet()).not.toBeInTheDocument();
    await expect.element(sidebarButton("Expand sidebar")).toHaveFocus();

    await userEvent.keyboard("{Enter}");
    await opened();
    await page.viewport(drawerSize.width, drawerSize.height);
    await expect.element(sheet()).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Open sidebar" })).toHaveFocus();
  });

  it.each([
    {
      part: "the top bar's button, in a window grown wide",
      from: phoneSize,
      focused: () => page.getByRole("button", { name: "Open sidebar" }),
      to: fullSize,
      takes: () => sidebarButton("Collapse sidebar"),
    },
    {
      part: "the wordmark, which the rail hides",
      from: fullSize,
      focused: () => page.getByRole("link", { name: "amplop" }),
      to: railSize,
      takes: () => sidebarButton("Expand sidebar"),
    },
  ])(
    "gives focus to the sidebar's button when a resize takes away $part",
    async ({ from, focused, to, takes }) => {
      await page.viewport(from.width, from.height);
      await render(<TopBarFrame />);
      focused().element().focus();
      await expect.element(focused()).toHaveFocus();

      await page.viewport(to.width, to.height);
      await expect.element(takes()).toHaveFocus();
    },
  );

  it.each([
    { bar: "hides the drawer's, to the first one shown", alone: true, takes: "Stop picking" },
    { bar: "comes before the drawer's, to the drawer's", alone: false, takes: "Open sidebar" },
  ])("gives focus, where a page's own button $bar", async ({ alone, takes }) => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    await render(<PickingFrame alone={alone} />);
    page.getByRole("button", { name: "Phone only" }).element().focus();

    // When
    await page.viewport(drawerSize.width, drawerSize.height);

    // Then
    await expect.element(page.getByRole("button", { name: takes })).toHaveFocus();
  });

  it("leaves focus in the page where it is when the layout changes", async () => {
    await page.viewport(fullSize.width, fullSize.height);
    await render(<TopBarFrame />);
    page.getByRole("button", { name: "Elsewhere" }).element().focus();
    await page.viewport(drawerSize.width, drawerSize.height);
    await frame();
    await frame();
    await expect.element(page.getByRole("button", { name: "Elsewhere" })).toHaveFocus();
  });

  it("shows an open item's detail on hover, and its name on the rail", async () => {
    const clock = fakeClock();
    await render(<Frame />);
    // React Aria shows tooltips on hover once the pointer is in use.
    await userEvent.click(page.getByText("The list"));

    await userEvent.hover(page.getByRole("button", { name: "Members" }));
    await clock.advance(restMs);
    await expect.element(page.getByRole("tooltip")).toHaveTextContent("2 members, 1 invited.");

    await userEvent.click(sidebarButton("Collapse sidebar"));
    await userEvent.hover(page.getByRole("button", { name: "Members" }));
    await clock.advance(restMs);
    await expect.element(page.getByRole("tooltip")).toHaveTextContent("Members");
  });

  it("shows a sub item's detail on hover", async () => {
    const clock = fakeClock();
    await render(
      <SidebarProvider open onOpenChange={() => {}}>
        <Sidebar label="Mail">
          <SidebarContent>
            <SidebarMenuSub>
              <SidebarMenuSubItem>
                <SidebarMenuSubButton href="#projects" detail="Clients/Northwind/Projects">
                  <span>Projects</span>
                </SidebarMenuSubButton>
              </SidebarMenuSubItem>
            </SidebarMenuSub>
          </SidebarContent>
        </Sidebar>
        <SidebarInset>
          <p>The list</p>
        </SidebarInset>
      </SidebarProvider>,
    );
    // React Aria shows tooltips on hover once the pointer is in use.
    await userEvent.click(page.getByText("The list"));

    await userEvent.hover(page.getByRole("link", { name: "Projects" }));
    await clock.advance(restMs);
    await expect.element(page.getByRole("tooltip")).toHaveTextContent("Clients/Northwind/Projects");
  });
});
