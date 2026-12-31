import type { ReactElement } from "react";
import { linkOptions, useLocation, type ToOptions } from "@tanstack/react-router";
import {
  ArrowLeftIcon,
  LinkIcon,
  LockIcon,
  MailIcon,
  ShieldIcon,
  UserPlusIcon,
  UsersIcon,
} from "lucide-react";
import { useSignedInSession } from "@/api/session";
import { NavItem, within } from "@/components/nav-item";
import {
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  useSidebar,
} from "@/components/ui/sidebar";
import { connectedAccountsName } from "@/features/mail/connected-accounts/text";
import { mailHref } from "@/features/mail/conversations/places";
import { maintenanceName } from "@/features/identity/maintenance/text";
import { membersName } from "@/features/identity/members/text";
import { registrationName } from "@/features/identity/registration/text";
import { securityName } from "@/features/identity/security/text";
import { systemEmailName } from "@/features/identity/system-email/text";

// The sidebar's own words; a page's name is its feature's.

const backToMail = "Back to mail";
const thisAmplop = "This amplop";

/**
 * A settings page, as the router names it.
 */
type SettingsPath = Extract<NonNullable<ToOptions["to"]>, `/settings/${string}`>;

/**
 * SettingsNav is the settings sidebar's content: Back to mail, the member's
 * own pages, then, for administrators, "This amplop".
 */
export function SettingsNav(): ReactElement {
  const pathname = useLocation({ select: (location) => location.pathname });
  const { dismiss: closeDrawer } = useSidebar();
  const session = useSignedInSession();
  const item = (to: SettingsPath, name: string, icon: typeof ShieldIcon) => (
    <NavItem
      href={linkOptions({ to })}
      name={name}
      icon={icon}
      isActive={within(pathname, to)}
      onPress={closeDrawer}
    />
  );

  return (
    <>
      <SidebarGroup>
        <SidebarMenu>
          <NavItem
            href={mailHref()}
            name={backToMail}
            icon={ArrowLeftIcon}
            isActive={false}
            onPress={closeDrawer}
          />
        </SidebarMenu>
      </SidebarGroup>
      <SidebarGroup>
        <SidebarMenu>
          {item("/settings/security", securityName, ShieldIcon)}
          {item("/settings/connected-accounts", connectedAccountsName, LinkIcon)}
        </SidebarMenu>
      </SidebarGroup>
      {session?.role === "admin" && (
        <SidebarGroup>
          <SidebarGroupLabel elementType="h2">{thisAmplop}</SidebarGroupLabel>
          <SidebarGroupContent>
            <SidebarMenu>
              {item("/settings/members", membersName, UsersIcon)}
              {item("/settings/registration", registrationName, UserPlusIcon)}
              {item("/settings/maintenance", maintenanceName, LockIcon)}
              {item("/settings/system-email", systemEmailName, MailIcon)}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      )}
    </>
  );
}
