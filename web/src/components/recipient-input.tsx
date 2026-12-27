import {
  useEffect,
  useEffectEvent,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactElement,
} from "react";
import { Button as AriaButton, Tag, TagGroup, TagList } from "react-aria-components";
import { CircleAlertIcon, XIcon } from "lucide-react";
import { cn } from "@/lib/cn";
import { useFocusHome } from "@/lib/focus-home";
import { parseRecipients } from "@/lib/recipients";

/**
 * What a chip's name adds after a value that isn't an address.
 */
const notAnAddress = "not an email address";

/**
 * Whether a recipient field's input holds text not yet a chip.
 */
export type Typing = "typing" | "idle";

/**
 * Keys that end an address being typed, as in Gmail. Enter is one only
 * while text is typed, so an empty field leaves it to the form.
 */
const separatorKeys = new Set([",", ";"]);

/**
 * RecipientInput is one recipient list as chips, one per address, then an
 * input whose text becomes chips on a comma, semicolon, or Enter, on
 * leaving, and on pasting a list. id is the input's, for its label; label
 * names the chips for assistive technology. isAddress tells an address
 * from text that isn't one, by the contract's rule. value is the list and
 * onChange receives the next one; onBlur runs when focus leaves the input,
 * after its text became chips. invalid marks the field; describedBy names
 * its description and error. readOnly locks it, e.g. while sending: no
 * typing, paste, or removal changes the list. A submit of the form around
 * it, however it starts, first keeps typed text as chips, so it is part of
 * what is sent. onTyping reports whether the input holds text not yet a chip
 * ("typing") or none ("idle"); a form counts typing as an edit, e.g.
 * before discarding.
 *
 * DESIGN: an address the contract refuses stays a chip, marked and named
 * "not an email address", so the member fixes or removes it in place; the
 * form's error says which. React Aria's TagGroup gives the chips one Tab
 * stop, arrows between them, and Delete or Backspace to remove one.
 */
export function RecipientInput({
  id,
  label,
  isAddress,
  value,
  onChange,
  onBlur,
  invalid = false,
  describedBy,
  readOnly = false,
  onTyping,
  className,
}: {
  id: string;
  label: string;
  isAddress: (value: string) => boolean;
  value: string[];
  onChange: (value: string[]) => void;
  onBlur?: () => void;
  invalid?: boolean;
  describedBy?: string;
  readOnly?: boolean;
  onTyping?: (state: Typing) => void;
  className?: string;
}): ReactElement {
  const [text, setText] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);
  const keys = chipKeys(value);
  const field = useRef<HTMLDivElement>(null);
  // The last chip takes the group of chips with it, so no chip is left to
  // take focus.
  useFocusHome(field, () => inputRef.current);

  // type sets the input's text and reports whether any is left unkept.
  function type(next: string): void {
    setText(next);
    onTyping?.(next.trim() === "" ? "idle" : "typing");
  }

  // keep adds the addresses in typed, if any, as chips.
  function keep(typed: string): void {
    if (readOnly) return;
    const added = parseRecipients(typed);
    type("");
    if (added.length > 0) onChange([...value, ...added]);
  }

  const keepTyped = useEffectEvent(() => keep(text));
  useEffect(() => {
    // Not left to blur: a press on Send need not move focus, e.g. a script's.
    // A listener on the form itself runs before its onSubmit, which React
    // calls from the page's root
    // (https://legacy.reactjs.org/blog/2020/10/20/react-v17.html#changes-to-event-delegation).
    const form = inputRef.current?.form;
    const onSubmit = () => keepTyped();
    form?.addEventListener("submit", onSubmit);
    return () => form?.removeEventListener("submit", onSubmit);
  }, []);

  function handleKeyDown(event: KeyboardEvent<HTMLInputElement>): void {
    if (separatorKeys.has(event.key) || (event.key === "Enter" && text.trim() !== "")) {
      event.preventDefault();
      keep(text);
      return;
    }
    if (event.key === "Backspace" && text === "" && value.length > 0 && !readOnly) {
      event.preventDefault();
      onChange(value.slice(0, -1));
    }
  }

  return (
    <div
      ref={field}
      data-slot="recipient-input"
      className={cn("flex min-w-0 flex-1 flex-wrap items-center gap-1", className)}
    >
      {value.length > 0 && (
        <TagGroup
          aria-label={label}
          // Refused here, not with disabledKeys: React Aria forgets which
          // chip has focus once it is disabled, so after a failed send
          // Delete would move focus to the input, not to the next chip.
          onRemove={(removed) => {
            if (!readOnly) onChange(value.filter((_, index) => !removed.has(keys[index])));
          }}
          className="contents"
        >
          <TagList className="contents">
            {value.map((address, index) => (
              <Chip
                key={keys[index]}
                id={keys[index]}
                address={address}
                valid={isAddress(address)}
                readOnly={readOnly}
              />
            ))}
          </TagList>
        </TagGroup>
      )}
      <input
        ref={inputRef}
        id={id}
        type="text"
        inputMode="email"
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
        readOnly={readOnly}
        aria-invalid={invalid}
        aria-describedby={describedBy}
        value={text}
        onChange={(event) => type(event.target.value)}
        onKeyDown={handleKeyDown}
        onBlur={() => {
          keep(text);
          onBlur?.();
        }}
        onPaste={(event) => {
          if (readOnly) return;
          const pasted = event.clipboardData.getData("text");
          // A single address pastes as typed text, to edit before it is kept.
          if (parseRecipients(pasted).length < 2) return;
          event.preventDefault();
          keep(`${text},${pasted}`);
        }}
        className="h-7 min-w-32 flex-1 bg-transparent px-1 text-base outline-none read-only:cursor-default md:text-sm pointer-coarse:h-9"
      />
    </div>
  );
}

/**
 * chipKeys returns a key for each address in value: the address and how
 * many times it came before, so a repeated address keeps its own chip.
 */
function chipKeys(value: string[]): string[] {
  const seen = new Map<string, number>();
  return value.map((address) => {
    const count = seen.get(address) ?? 0;
    seen.set(address, count + 1);
    return `${count}:${address}`;
  });
}

/**
 * Chip is one address in a RecipientInput, marked when valid is false.
 * readOnly hides its remove button, which keeps its room.
 */
function Chip({
  id,
  address,
  valid,
  readOnly,
}: {
  id: string;
  address: string;
  valid: boolean;
  readOnly: boolean;
}): ReactElement {
  return (
    <Tag
      id={id}
      textValue={valid ? address : `${address}, ${notAnAddress}`}
      className={cn(
        "inline-flex h-7 max-w-full cursor-default items-center gap-0.5 rounded-full pr-0.5 pl-2.5 text-sm outline-none data-focus-visible:focus-ring pointer-coarse:h-9",
        valid ? "bg-secondary" : "bg-destructive-tint text-destructive",
      )}
    >
      {/* So the mark does not rely on colour alone, as a field's error
          (ErrorLine). */}
      {!valid && <CircleAlertIcon aria-label={notAnAddress} className="mr-1 size-3.5 shrink-0" />}
      {/* The whole address on hover when a long one is cut short. */}
      <span className="truncate" translate="no" title={address}>
        {address}
      </span>
      {/* React Aria names it "Remove" and the chip's name. Out of the Tab
          order, as React Spectrum's tags are: one Tab stop reaches the
          chips, and Delete or Backspace removes one, which React Aria
          tells keyboard users. */}
      <AriaButton
        slot="remove"
        excludeFromTabOrder
        // A 44 px touch target around the small button (DESIGN.md
        // "Control height"), as the sidebar's actions have.
        className={cn(
          "relative grid size-6 shrink-0 place-items-center rounded-full transition-colors outline-none after:absolute after:-inset-1.5 hover:bg-accent data-focus-visible:focus-ring pointer-coarse:size-8 pointer-fine:after:hidden",
          readOnly && "invisible",
        )}
      >
        <XIcon className="size-3.5" aria-hidden="true" />
      </AriaButton>
    </Tag>
  );
}
