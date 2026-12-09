import { useRef, useState, type ReactElement } from "react";
import { ToggleButton } from "react-aria-components";
import { EllipsisVerticalIcon, ExternalLinkIcon } from "lucide-react";
import { Button, buttonVariants } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tooltip, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import type { Conversation } from "./mail-data";
import { LabelMenuItems, LabelPicker, pickersFor, type Picker } from "./label-menu";
import type { Label } from "./labels";
import type { Performed } from "./perform";
import type { Place } from "./places";
import { actionsFor, changeable, type Action, type Changers } from "./rules";
import { laidOut } from "./slots";
import { moreName, openInGmail, opensInNewTab } from "./text";
import { actionWords } from "./words";

/**
 * ConversationToolbar is a conversation's actions in the reading pane's
 * toolbar, as its state in list offers them: the state's first action,
 * Delete, Mark read or unread, Star, then More with Move to… and Labels…,
 * which open their picker under More (LabelPicker, of labels, under their
 * account's name when headings is set), Report spam, and Open in Gmail,
 * providerUrl, in a new tab. Only Open in Gmail while its account takes no
 * actions (changers), and no More while that is gone too. The same buttons
 * show at every width: what More holds is chosen, e.g. Report spam
 * (inMore), never moved there for lack of room. onAction runs an action or
 * a change; accountName names an account.
 */
export function ConversationToolbar({
  conversation,
  list,
  providerUrl,
  headings,
  labels,
  accountName,
  changers,
  onAction,
}: {
  conversation: Conversation;
  list: Place;
  providerUrl: string | null | undefined;
  headings: boolean;
  labels: readonly Label[];
  accountName: (accountId: number) => string;
  changers: Changers;
  onAction: (act: Performed) => void;
}): ReactElement {
  // Each button keeps its slot as its key, so focus stays on it as its
  // action changes, e.g. Archive to Move to Inbox.
  const { buttons, more } = laidOut(actionsFor([conversation], list, changers));
  const own = changeable([conversation], changers);
  const gmail = providerUrl && isHttps(providerUrl) ? providerUrl : undefined;
  const offersMore = pickersFor(own, list).length > 0 || more.length > 0 || gmail !== undefined;
  // The label picker More opened, under More's button.
  const [picker, setPicker] = useState<Picker | null>(null);
  const moreButton = useRef<HTMLButtonElement>(null);
  return (
    <>
      {buttons.map(({ slot, action }) =>
        slot === "star" ? (
          <StarToggle key={slot} starred={conversation.starred} onPress={() => onAction(action)} />
        ) : (
          <ActionButton key={slot} action={action} onAction={onAction} />
        ),
      )}
      {offersMore && (
        <DropdownMenuTrigger>
          <TooltipTrigger>
            <Button ref={moreButton} variant="ghost" size="icon" aria-label={moreName}>
              <EllipsisVerticalIcon aria-hidden="true" />
            </Button>
            <Tooltip>{moreName}</Tooltip>
          </TooltipTrigger>
          <DropdownMenu placement="bottom end" className="w-auto">
            <LabelMenuItems conversations={own} list={list} onOpen={setPicker} />
            {more.map((action) => {
              const { label, icon: Icon } = actionWords[action];
              return (
                <DropdownMenuItem key={action} onAction={() => onAction(action)}>
                  <Icon aria-hidden="true" />
                  {label}
                </DropdownMenuItem>
              );
            })}
            {gmail && (
              <DropdownMenuItem
                href={gmail}
                target="_blank"
                rel="noopener noreferrer"
                textValue={`${openInGmail} ${opensInNewTab}`}
              >
                <ExternalLinkIcon aria-hidden="true" />
                {openInGmail}
                <span className="sr-only">{opensInNewTab}</span>
              </DropdownMenuItem>
            )}
          </DropdownMenu>
        </DropdownMenuTrigger>
      )}
      <LabelPicker
        picker={picker}
        triggerRef={moreButton}
        onClose={() => setPicker(null)}
        conversations={[conversation]}
        list={list}
        headings={headings}
        labels={labels}
        accountName={accountName}
        canChange={(id) => changers.has(id)}
        onAct={(act) => onAction(act)}
      />
    </>
  );
}

/**
 * isHttps reports whether url is a secure web address, the only kind the
 * toolbar links to.
 */
function isHttps(url: string): url is `https://${string}` {
  return url.startsWith("https://");
}

/**
 * ActionButton is one action's icon button, named by its tooltip's words.
 */
function ActionButton({
  action,
  onAction,
}: {
  action: Action;
  onAction: (action: Action) => void;
}): ReactElement {
  const { label, icon: Icon } = actionWords[action];
  return (
    <TooltipTrigger>
      <Button variant="ghost" size="icon" aria-label={label} onPress={() => onAction(action)}>
        <Icon aria-hidden="true" />
      </Button>
      <Tooltip>{label}</Tooltip>
    </TooltipTrigger>
  );
}

/**
 * StarToggle stars or unstars the conversation, its pressed state the
 * star.
 */
function StarToggle({ starred, onPress }: { starred: boolean; onPress: () => void }): ReactElement {
  const { label, icon: Icon } = actionWords.star;
  return (
    <TooltipTrigger>
      <ToggleButton
        aria-label={label}
        isSelected={starred}
        onPress={onPress}
        className={buttonVariants({ variant: "ghost", size: "icon" })}
      >
        <Icon aria-hidden="true" className={cn(starred && "fill-current")} />
      </ToggleButton>
      <Tooltip>{label}</Tooltip>
    </TooltipTrigger>
  );
}
