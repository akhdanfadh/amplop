import { useCallback, useRef, useState, type ReactElement, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { useLandmark } from "react-aria/useLandmark";
import { cn } from "@/lib/cn";
import { Logo } from "@/components/logo";
import { MemberMenu } from "./member-menu";
import { useArrival } from "./use-arrival";
import { OfflineBanner } from "@/components/offline-banner";
import { InsideLayout } from "@/components/signed-out-layout";
import { UpdatingBanner } from "@/components/updating-banner";
import { arriveIn, canHoldFocus, homeOf, useFocusHome } from "@/lib/focus-home";
import { ProvideTopBarSlot } from "@/components/top-bar-slot";
import { SessionEndedBanner } from "@/components/session-ended-banner";
import { SyncStopped } from "@/features/mail/connected-accounts/sync-stopped";
import { useCompose } from "@/features/mail/outgoing-messages/compose-store";
import { MaintenanceBanner } from "@/components/maintenance-banner";
import { RestoreNoticeBanner } from "@/features/identity/restore-notice/banner";
import { SetupReminder } from "@/features/identity/setup-reminder/reminder";
import { SystemEmailChanged } from "@/features/identity/system-email/changed-banner";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarInset,
  SidebarProvider,
  SidebarTrigger,
  useSidebar,
} from "@/components/ui/sidebar";
import { localStore, sidebarOpenKey } from "@/lib/local-store";

/**
 * The logo is a link to the start page, as in most apps; as tall as the
 * header's buttons beside it.
 */
const logoLinkClass =
  "-mx-1 flex h-8 shrink-0 items-center rounded-md px-1 outline-none focus-visible:focus-ring pointer-coarse:h-11";

/**
 * Frame is the signed-in app around a page (DESIGN.md "Layout"):
 * a sidebar named label with nav in it and the member menu at the bottom,
 * and children beside it. Below 1024 px the sidebar is a drawer that a top
 * bar opens. The frame fills the window; that section says what scrolls in
 * it.
 */
export function Frame({
  label,
  nav,
  children,
}: {
  label: string;
  nav: ReactNode;
  children: ReactNode;
}): ReactElement {
  // The member's choice for the full layout, kept for the next visit; the
  // sidebar keeps the rail's and the drawer's itself.
  const [open, setOpen] = useState(() => localStore.getItem(sidebarOpenKey) !== "false");
  const store = useCallback((value: boolean) => {
    setOpen(value);
    localStore.setItem(sidebarOpenKey, String(value));
  }, []);
  const [slot, setSlot] = useState<HTMLElement | null>(null);
  // Whether the compose window covers the page, which hides the frame's
  // signed-out banner under it.
  const covering = useCompose().state.covering;
  // The page is a landmark React Aria knows, so F6 goes from it to the
  // compose window, the Undo bar, or a toast, and back: React Aria moves
  // only between landmarks it knows. It goes back to what last had focus in
  // the page, and calls focus, below, where nothing had it or what did has
  // gone. Behind the full-screen compose window that does nothing: a wait for
  // the page would take focus out of the window once that leaves full screen.
  const pageRef = useRef<HTMLDivElement>(null);
  // NOTE: React Aria forgets what last had focus when focus is another
  // function (react-aria, useLandmark), which its docs do not say.
  const focus = useCallback(() => {
    if (canHoldFocus(pageRef.current)) arriveIn(pageRef.current);
  }, []);
  const { landmarkProps } = useLandmark(
    { role: "region", "aria-label": `${label} page`, focus },
    pageRef,
  );
  // A page's outermost element is its region; one without a home, the box.
  useFocusHome(pageRef, () => {
    const page = pageRef.current;
    return (page?.firstElementChild && homeOf(page.firstElementChild)) ?? page;
  });
  useArrival(pageRef);

  return (
    <SidebarProvider open={open} onOpenChange={store}>
      <Sidebar label={label}>
        <SidebarHeader className="flex-row items-center gap-2">
          <SidebarTrigger />
          <SidebarLogo />
        </SidebarHeader>
        <SidebarContent>{nav}</SidebarContent>
        <SidebarFooter>
          <MemberMenu />
        </SidebarFooter>
      </Sidebar>
      <SidebarInset className="h-svh overflow-y-auto">
        <TopBar slotRef={setSlot} />
        {/* Stacked, the conditions of the moment, then the news, then the setup
            still owed; an ended session first: nothing here can be saved. Of
            the news, a restore before a change of system email: it is the
            wider one, and can be why that change shows again. */}
        <SessionEndedBanner place="frame" covering={covering} />
        <OfflineBanner />
        <UpdatingBanner place="frame" covering={covering} />
        <SyncStopped />
        <MaintenanceBanner place="frame" covering={covering} />
        <RestoreNoticeBanner />
        <SystemEmailChanged />
        <SetupReminder />
        {/* Relative, so what is placed absolutely in a page, e.g. a
            screen-reader-only label, is placed in this box and scrolls
            with it, instead of stretching the whole page.

            Its least height keeps the page readable under many banners in a
            low window or with large text (WCAG 2.2, 1.4.10 and 1.4.4): in
            rem, so it grows with the text, and low enough that a phone on
            its side with three banners has it without scrolling. Never more
            than half the window, because a mail list keeps its scroll to
            itself (GridList): one that filled the window would leave
            nothing to scroll the top bar back by. */}
        <div
          ref={pageRef}
          {...landmarkProps}
          data-slot="page"
          className="relative flex min-h-[min(12rem,50svh)] flex-1 flex-col overflow-auto outline-none focus-visible:focus-ring-inset"
        >
          <InsideLayout value={true}>
            <ProvideTopBarSlot box={slot}>{children}</ProvideTopBarSlot>
          </InsideLayout>
        </div>
      </SidebarInset>
    </SidebarProvider>
  );
}

/**
 * SidebarLogo is the logo in the sidebar's header, absent on the rail. In the
 * drawer it closes that too, as the nav's links do.
 */
function SidebarLogo(): ReactElement {
  const { dismiss } = useSidebar();
  return (
    <Link
      to="/"
      onClick={dismiss}
      className={cn(logoLinkClass, "group-data-[collapsible=icon]:hidden")}
    >
      <Logo className="h-5" />
    </Link>
  );
}

/**
 * TopBar holds the drawer's button where the sidebar is a drawer, and is
 * absent elsewhere. After the button, a page's own bar, which slotRef
 * receives the box of, takes the logo's place; a page without one shows
 * the logo. A picking bar takes the button's place too.
 */
function TopBar({ slotRef }: { slotRef: (box: HTMLElement | null) => void }): ReactElement | null {
  const { isDrawer } = useSidebar();
  if (!isDrawer) return null;

  return (
    // The sidebar header's padding, so the drawer's button opens over the
    // top bar's in the same place.
    <header className="group/top-bar flex shrink-0 items-center gap-2 border-b p-3">
      {/* A page's picking bar leads with its own arrow, which stops
          picking (PickingBar). */}
      <SidebarTrigger className="group-has-data-[slot=picking-bar]/top-bar:hidden" />
      <Link
        to="/"
        className={cn(
          logoLinkClass,
          "group-has-[[data-slot=top-bar-slot]:not(:empty)]/top-bar:hidden",
        )}
      >
        <Logo className="h-5" />
      </Link>
      <div
        ref={slotRef}
        data-slot="top-bar-slot"
        className="flex min-w-0 flex-1 items-center gap-2 empty:hidden"
      />
    </header>
  );
}
