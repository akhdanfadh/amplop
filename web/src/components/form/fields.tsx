import { Fragment, useEffect, useRef, useState, type ReactElement, type ReactNode } from "react";
import { useAndroidBack } from "@/hooks/use-android-back";
import { cn } from "@/lib/cn";
import type { ListedAccount } from "@/api/generated/model";
import { accountDot } from "@/components/account-mark";
import { ErrorLine } from "@/components/error-line";
import { PasswordInput } from "@/components/password-input";
import { RecipientInput, type Typing } from "@/components/recipient-input";
import { Field, FieldDescription, FieldLabel, FieldTitle } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import {
  InputOTP,
  InputOTPGroup,
  InputOTPSeparator,
  InputOTPSlot,
} from "@/components/ui/input-otp";
import { FieldRoot, type ControlProps } from "./field-root";

/**
 * What every shared field takes: its label, a description shown before the
 * control, and whether the field may be left empty, which the label then
 * says. labelAction, e.g. a "Forgot password?" link, sits at the end of the
 * label's line, or under the control where the field is too narrow for both,
 * and comes after the control in Tab order.
 */
type FieldProps = {
  label: string;
  description?: string;
  optional?: boolean;
  labelAction?: ReactNode;
};

/**
 * ignoredByManagers holds the props that ask password managers to leave
 * alone a field whose autoComplete is "off", a value that is not the
 * member's own, e.g. a mail server's username and password: a manager
 * could fill in the member's amplop sign-in there, which amplop would then
 * send to that server, or offer to save the field as one. Each manager
 * reads its own attribute (1Password, LastPass, Bitwarden, Dashlane, in
 * that order), but Bitwarden reads its one only where the member turned
 * that on, off by default since bitwarden/clients#22620. Browsers' own
 * managers read none: they may still offer to fill or save what is sent.
 */
const ignoredByManagers = {
  "data-1p-ignore": true,
  "data-lpignore": "true",
  "data-bwignore": true,
  "data-form-type": "other",
};

/**
 * The box of a control that is no input, e.g. a select's button, while its
 * form sends, as a read-only input draws its own.
 */
const sendingBoxClass = "bg-muted dark:bg-muted";
/**
 * A select while its form sends: disabled, as React Aria's has no read-only
 * state, and drawn as the read-only fields around it are, not faded.
 */
const sendingSelectClass = "data-disabled:opacity-100";

/**
 * TextField is the current field as a one-line text input. autoComplete
 * tells the browser what it holds; "off" is for a value that is not the
 * member's own, e.g. a mail server's host or username, which password
 * managers then leave alone, and other values join with the first field
 * that needs one. text "literal" is typed exactly, e.g. a host name, so a
 * phone neither capitalises nor corrects it. inputMode picks a phone's
 * keyboard, e.g. "numeric" for a number that names something, like a port,
 * which arrow keys must not change as they do in type "number" (GOV.UK
 * Design System, "Asking for numbers"). width "short" fits a few
 * characters.
 */
export function TextField({
  autoComplete,
  text = "prose",
  inputMode,
  width = "full",
  ...frame
}: FieldProps & {
  autoComplete: "off";
  text?: "prose" | "literal";
  inputMode?: "numeric";
  width?: "full" | "short";
}): ReactElement {
  return (
    <FieldFrame {...frame}>
      {(control, change) => (
        <Input
          {...control}
          {...(autoComplete === "off" && ignoredByManagers)}
          onChange={(event) => change(event.target.value)}
          type="text"
          autoComplete={autoComplete}
          inputMode={inputMode}
          autoCapitalize={text === "literal" ? "none" : undefined}
          spellCheck={text === "literal" ? false : undefined}
          className={cn(width === "short" && "max-w-32")}
        />
      )}
    </FieldFrame>
  );
}

/**
 * EmailField is the current field as an email address input. autoComplete
 * tells the browser which address it holds: "username" for one that signs
 * in to amplop, so a password manager saves it with the password, "email" for
 * another of the member's own, "off" for anyone else's, which password
 * managers then leave alone.
 */
export function EmailField({
  autoComplete,
  ...text
}: FieldProps & { autoComplete: "username" | "email" | "off" }): ReactElement {
  return (
    <FieldFrame {...text}>
      {(control, change) => (
        <Input
          {...control}
          {...(autoComplete === "off" && ignoredByManagers)}
          onChange={(event) => change(event.target.value)}
          // The browser also strips spaces around the value of type "email"
          // (HTML's value sanitization), as the server does.
          type="email"
          autoComplete={autoComplete}
          autoCapitalize="none"
          spellCheck={false}
        />
      )}
    </FieldFrame>
  );
}

/**
 * PasswordField is the current field as a password input with a button that
 * shows it. autoComplete is "current-password" to sign in, "new-password" to
 * choose one, "one-time-code" for a code issued elsewhere, e.g. the setup
 * token, which Chrome and Safari then read as a code rather than a
 * password (Firefox may still fill a saved password there), or
 * "off" for a password that is not the member's own, e.g. a mail server's.
 * toggle names the password in the button's label, e.g. "Show new password
 * confirmation"; it defaults to the label in lowercase. describedBy is the
 * id of an element outside the field that a screen reader reads before the
 * field's own description, e.g. a notice above it.
 */
export function PasswordField({
  autoComplete,
  toggle,
  describedBy,
  ...text
}: FieldProps & {
  autoComplete: "current-password" | "new-password" | "one-time-code" | "off";
  toggle?: string;
  describedBy?: string | undefined;
}): ReactElement {
  // Browsers ignore "off" on a password (MDN, "autocomplete": preventing
  // autofilling), so another service's is sent as "new-password", which
  // they do not fill with a saved password, though they may offer a new
  // one, and password managers are asked to leave it alone.
  const ignored = autoComplete === "off";
  return (
    <FieldFrame {...text} describedBy={describedBy}>
      {(control, change) => (
        <PasswordInput
          {...control}
          {...(ignored && ignoredByManagers)}
          onChange={(event) => change(event.target.value)}
          label={toggle ?? text.label.toLowerCase()}
          type="password"
          autoComplete={ignored ? "new-password" : autoComplete}
          // Shown, the password is a text input, where a phone's keyboard
          // may capitalise or correct it (GOV.UK Design System, "Password
          // input": do not spellcheck or autocapitalise).
          autoCapitalize="none"
          spellCheck={false}
        />
      )}
    </FieldFrame>
  );
}

/**
 * ChoiceField is the current field as one choice among options, each a
 * radio with its label and a line about it, under the field's label, which
 * names the group. Its value is the chosen option's value.
 */
export function ChoiceField({
  label,
  description,
  options,
}: Omit<FieldProps, "optional" | "labelAction"> & {
  options: readonly { value: string; label: string; description: string }[];
}): ReactElement {
  return (
    // Not a fieldset: the radio group carries the name, and a fieldset
    // around it would announce it twice.
    <FieldRoot<string> className="flex flex-col gap-2" description={description}>
      {({
        control: { id, readOnly: sending, "aria-invalid": invalid, ...control },
        change,
        descriptionId,
        errorId,
        errors,
      }) => (
        <>
          <FieldTitle id={`${id}-label`} className={cn(invalid && "text-destructive")}>
            {label}
          </FieldTitle>
          {description && <FieldDescription id={descriptionId}>{description}</FieldDescription>}
          <RadioGroup
            name={control.name}
            value={control.value}
            isReadOnly={sending}
            isInvalid={invalid}
            aria-labelledby={`${id}-label`}
            aria-describedby={description && descriptionId}
            onChange={(value) => {
              // React Aria types the value as a string; keep only an offered one.
              const option = options.find((offered) => offered.value === value);
              if (option) change(option.value);
            }}
          >
            {options.map((option) => (
              <RadioGroupItem
                key={option.value}
                value={option.value}
                // The line about the option sits in its row, so a press on it
                // chooses it, but only the label names it.
                aria-labelledby={`${id}-${option.value}-label`}
                // Focus lands on a radio, not the group, so each names the error.
                aria-describedby={[`${id}-${option.value}`, invalid && errorId]
                  .filter(Boolean)
                  .join(" ")}
                onBlur={control.onBlur}
                className="items-start py-1 *:data-[slot=radio-group-indicator]:mt-0.5"
              >
                <span className="flex flex-col gap-0.5">
                  <span id={`${id}-${option.value}-label`}>{option.label}</span>
                  <span id={`${id}-${option.value}`} className="text-muted-foreground">
                    {option.description}
                  </span>
                </span>
              </RadioGroupItem>
            ))}
          </RadioGroup>
          {invalid && <ErrorLine id={errorId} errors={errors} />}
        </>
      )}
    </FieldRoot>
  );
}

/**
 * SelectOption is one choice of a SelectField: the value the field takes,
 * the words it shows in the list, what goes before them, e.g. an account's
 * mark, and how many steps it sits in, e.g. a label under two others.
 * whole, when given, is the words that name it alone, which screen readers
 * hear and the closed field shows, e.g. a label's path where the list
 * shows its own name under its parent's.
 */
export type SelectOption = {
  value: string;
  label: string;
  whole?: string;
  before?: ReactNode;
  depth?: number;
};

/**
 * SelectField is the current field as one choice from a list that opens
 * under it, e.g. the label a new one nests under. Its value is the chosen
 * option's value.
 */
export function SelectField({
  label,
  description,
  optional,
  options,
}: Omit<FieldProps, "labelAction"> & { options: readonly SelectOption[] }): ReactElement {
  return (
    <FieldRoot<string> as={Field} description={description}>
      {({
        control: { readOnly: sending, "aria-invalid": invalid, ...control },
        change,
        descriptionId,
        errorId,
        errors,
      }) => (
        <>
          <Select
            name={control.name}
            className="flex w-full flex-col gap-3"
            value={control.value}
            onChange={(value) => {
              // React Aria types the value as a key; keep only an offered one.
              const option = options.find((offered) => offered.value === value);
              if (option) change(option.value);
            }}
            isDisabled={sending}
            isInvalid={invalid}
            aria-describedby={control["aria-describedby"]}
            onBlur={control.onBlur}
          >
            <FieldLabel>
              {label}
              {optional && (
                <span className="font-normal text-muted-foreground">{" (optional)"}</span>
              )}
            </FieldLabel>
            {description && <FieldDescription id={descriptionId}>{description}</FieldDescription>}
            <SelectTrigger
              className={cn("w-full", sending && [sendingBoxClass, sendingSelectClass])}
            >
              <SelectValue className="flex min-w-0 items-center gap-2 truncate">
                {({ defaultChildren }) => {
                  const chosen = options.find((option) => option.value === control.value);
                  if (chosen?.whole === undefined) return defaultChildren;
                  return (
                    <>
                      {chosen.before}
                      <span dir="auto" className={optionTextClass}>
                        {chosen.whole}
                      </span>
                    </>
                  );
                }}
              </SelectValue>
            </SelectTrigger>
            <SelectContent>
              {options.map((option) => (
                <SelectItem
                  key={option.value}
                  id={option.value}
                  textValue={option.whole ?? option.label}
                  aria-label={option.whole}
                  // Steps in as the sidebar's tree does, in rem so it grows
                  // with the text.
                  style={
                    option.depth ? { paddingLeft: `${0.5 + option.depth * 0.875}rem` } : undefined
                  }
                >
                  {option.before}
                  <span dir="auto" className={optionTextClass}>
                    {option.label}
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {invalid && <ErrorLine id={errorId} errors={errors} />}
        </>
      )}
    </FieldRoot>
  );
}

/**
 * CodeField is the current field as a one-time code of length characters
 * in two halves, one box per character, e.g. an authenticator's six digits.
 * pattern is the characters it takes, e.g. input-otp's REGEXP_ONLY_DIGITS,
 * inputMode picks a phone's keyboard, e.g. "numeric" for the number pad,
 * and paste turns pasted text into the code, e.g. dropping its spaces.
 */
export function CodeField({
  length,
  pattern,
  inputMode,
  paste,
  ...text
}: FieldProps & {
  length: number;
  pattern: string;
  inputMode: "numeric" | "text";
  paste?: (text: string) => string;
}): ReactElement {
  const half = Math.ceil(length / 2);

  return (
    <FieldFrame {...text}>
      {(control, change) => (
        <InputOTP
          {...control}
          onChange={change}
          maxLength={length}
          pattern={pattern}
          inputMode={inputMode}
          pasteTransformer={paste}
          // Lets the browser fill a code an SMS or a password manager holds
          // (HTML's autocomplete "one-time-code").
          autoComplete="one-time-code"
          autoCapitalize="none"
          spellCheck={false}
          containerClassName="max-w-full flex-wrap gap-2"
        >
          {[0, half].map((start) => (
            <Fragment key={start}>
              <InputOTPGroup className="min-w-0 flex-1 basis-24">
                {Array.from({ length: Math.min(half, length - start) }, (_, offset) => (
                  <InputOTPSlot
                    key={start + offset}
                    index={start + offset}
                    // The input, not a box, says the field is invalid; a box
                    // only takes its colour.
                    className={cn(
                      "group-data-[invalid=true]/field:border-destructive",
                      control.readOnly && sendingBoxClass,
                    )}
                  />
                ))}
              </InputOTPGroup>
              {start === 0 && <InputOTPSeparator />}
            </Fragment>
          ))}
        </InputOTP>
      )}
    </FieldFrame>
  );
}

/**
 * The message editor's rows: one card with a row each for From, the
 * recipient lists, and the subject, a muted label on the left and the value
 * on the right, divided by hairlines, then the message. The label column is
 * as wide as "Subject", the longest label. Each row is a size container:
 * narrower than 24rem, e.g. on a phone or with text at 200%, the label sits
 * above the value, which then has the row's whole width. A label is as
 * tall as its value's first line.
 *
 * DESIGN: so a list that wraps keeps its label level with its first line.
 */
const rowLabelClass =
  "h-8 w-14 shrink-0 font-normal text-muted-foreground pointer-coarse:h-9 @max-sm:h-6 @max-sm:w-auto @max-sm:flex-1";
/**
 * A row's line: the label, the value, and anything after it.
 */
const rowLineClass = "flex items-start gap-3 px-4 py-1.5 @max-sm:flex-wrap @max-sm:gap-y-0";
/**
 * The value of a row whose label sits above it.
 */
const narrowValueClass = "@max-sm:order-last @max-sm:basis-full";
/**
 * Lines under a row's value, e.g. its error, start where the value does:
 * the row's padding, the label, and the gap.
 */
const underValueClass = "px-4 pb-2 pl-21 @max-sm:pl-4";

/**
 * An option's words, e.g. an account's address in From or a label in Nest
 * under: cut short in the button, whole in the list, so two long ones alike
 * at the start can be told apart.
 */
const optionTextClass =
  "min-w-0 truncate in-data-[slot=select-item]:whitespace-normal in-data-[slot=select-item]:wrap-anywhere";

/**
 * What an account option that can't send says after its address.
 */
const needsReconnectMark = "(needs reconnecting)";

/**
 * FromField is the current field as the message editor's From row: the
 * account a message goes from, by its id, 0 while none is chosen. accounts
 * are the member's connected accounts; one the server doesn't report as
 * usable needs reconnecting and can't be chosen. description says
 * something about the choice under the row, e.g. that the chosen account
 * didn't receive the message answered.
 */
export function FromField({
  label,
  accounts,
  description,
}: {
  label: string;
  accounts: readonly ListedAccount[];
  description?: string;
}): ReactElement {
  const [isListOpen, setIsListOpen] = useState(false);
  // Before a message at full screen, which would dock from under the list.
  useAndroidBack(isListOpen, () => setIsListOpen(false));
  return (
    <RowFrame<number> description={description}>
      {(control, change) => (
        <Select
          isOpen={isListOpen}
          onOpenChange={setIsListOpen}
          id={control.id}
          name={control.name}
          className="flex w-full items-center gap-3 px-4 py-1.5 @max-sm:flex-wrap @max-sm:gap-y-0"
          placeholder="Choose an account"
          value={control.value === 0 ? null : control.value}
          onChange={(value) => change(value === null ? 0 : Number(value))}
          // An account the server doesn't list as able to send, whose send
          // it would refuse.
          disabledKeys={accounts
            .filter((account) => !account.allowedActions.includes("send"))
            .map((account) => account.id)}
          isDisabled={control.readOnly}
          isInvalid={control["aria-invalid"]}
          aria-describedby={control["aria-describedby"]}
          onBlur={control.onBlur}
        >
          {/* Narrow, the label takes its own line and the button keeps its
              width, its text in line with the label. */}
          <Label className={cn(rowLabelClass, "flex items-center @max-sm:basis-full")}>
            {label}
          </Label>
          {/* Quiet until pointed at: no outline at rest, a hover tint, then
              the list; its chevron and label mark it. */}
          <SelectTrigger
            size="sm"
            className={cn(
              "w-auto max-w-full min-w-0 border-transparent bg-transparent px-2 hover:bg-accent data-pressed:bg-accent dark:bg-transparent dark:hover:bg-accent",
              "@max-sm:-ml-2",
              // 14 px at every width, as the labels and chips are. Inputs
              // keep 16 px on phones so Safari doesn't zoom in on focus;
              // a button never zooms.
              "text-sm",
              control.readOnly && sendingSelectClass,
            )}
          >
            <SelectValue className="min-w-0" />
          </SelectTrigger>
          <SelectContent className="min-w-64">
            {accounts.map((account) => (
              <SelectItem
                key={account.id}
                id={account.id}
                // Typing an option's start selects it, so its words are
                // what the member sees: address, then name.
                textValue={
                  account.name === null ? account.email : `${account.email} ${account.name}`
                }
              >
                {/* The account's mark, as everywhere it is named (DESIGN.md
                    "Colour"), then its address, which recipients see, and
                    its name, which only the member does. */}
                <span
                  aria-hidden="true"
                  data-slot="account-dot"
                  className={cn(
                    "size-2 shrink-0 self-center rounded-full",
                    accountDot(account.color),
                  )}
                />
                {/* In the button both shrink and end with "..." when the row
                    is too narrow; in the open list they wrap, so every
                    account reads in full. */}
                <span translate="no" className={optionTextClass}>
                  {account.email}
                </span>
                {account.name !== null && (
                  <span className={cn(optionTextClass, "text-muted-foreground")}>
                    {account.name}
                  </span>
                )}
                {account.status !== "usable" && ` ${needsReconnectMark}`}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )}
    </RowFrame>
  );
}

/**
 * FixedRow is a message editor's row whose value can't change, e.g. From
 * while a refused message is sent again with edits: label, then children
 * as text, where a field's value would be, top-aligned with the label as
 * it wraps.
 */
export function FixedRow({
  label,
  children,
}: {
  label: string;
  children: ReactNode;
}): ReactElement {
  return (
    <div className="@container border-b">
      <div className={rowLineClass}>
        <span className={cn(rowLabelClass, "flex items-center text-sm")}>{label}</span>
        <span
          className={cn(
            "flex min-h-8 min-w-0 flex-1 items-start gap-2 px-1 py-1.5 text-sm wrap-anywhere pointer-coarse:min-h-9 pointer-coarse:py-2",
            narrowValueClass,
          )}
        >
          {children}
        </span>
      </div>
    </div>
  );
}

/**
 * RecipientsField is the current field as a message editor's row of
 * recipient chips, e.g. To. isAddress is the contract's rule for one
 * address, which marks a chip that isn't one. after sits at the row's end,
 * e.g. the buttons that add Cc and Bcc. onTyping reports whether the row
 * holds typed text not yet a chip, which a form counts as an edit.
 */
export function RecipientsField({
  label,
  isAddress,
  after,
  onTyping,
}: {
  label: string;
  isAddress: (value: string) => boolean;
  after?: ReactNode;
  onTyping?: (state: Typing) => void;
}): ReactElement {
  return (
    <RowFrame<string[]>>
      {(control, change) => (
        <div className={rowLineClass}>
          <Label htmlFor={control.id} className={rowLabelClass}>
            {label}
          </Label>
          <RecipientInput
            id={control.id}
            label={label}
            isAddress={isAddress}
            value={control.value}
            onChange={change}
            onBlur={control.onBlur}
            invalid={control["aria-invalid"]}
            describedBy={control["aria-describedby"]}
            readOnly={control.readOnly}
            onTyping={onTyping}
            className={cn("min-h-8 pointer-coarse:min-h-9", narrowValueClass)}
          />
          {after}
        </div>
      )}
    </RowFrame>
  );
}

/**
 * SubjectField is the current field as a message editor's one-line text
 * row, e.g. Subject, without a box of its own.
 */
export function SubjectField({ label }: { label: string }): ReactElement {
  return (
    <RowFrame<string>>
      {(control, change) => (
        <div className={rowLineClass}>
          <Label htmlFor={control.id} className={cn(rowLabelClass, "flex items-center")}>
            {label}
          </Label>
          <input
            {...control}
            onChange={(event) => change(event.target.value)}
            type="text"
            autoComplete="off"
            className={cn(
              "h-8 min-w-0 flex-1 bg-transparent px-1 text-base outline-none md:text-sm pointer-coarse:h-9",
              narrowValueClass,
            )}
          />
        </div>
      )}
    </RowFrame>
  );
}

/**
 * MessageField is the current field as a message editor's message: a text
 * area without a box of its own, named label for assistive technology.
 * focus "mount" moves focus into it when it appears, e.g. a reply's, whose
 * recipients are already filled in. size "grow" grows it with its text up
 * to most of the window, then scrolls it; "fill" fills the height its editor
 * gives it, e.g. the compose window's, and scrolls it there; "fill-grow"
 * fills that height and grows past it, so the editor's rows scroll as one.
 */
export function MessageField({
  label,
  focus,
  size = "grow",
}: {
  label: string;
  focus?: "mount";
  size?: "grow" | "fill" | "fill-grow";
}): ReactElement {
  const ref = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (focus === "mount") ref.current?.focus();
  }, [focus]);

  return (
    <RowFrame<string> divider="none" height={size === "grow" ? "content" : size}>
      {(control, change) => (
        <textarea
          {...control}
          ref={ref}
          aria-label={label}
          onChange={(event) => change(event.target.value)}
          className={cn(
            // As it reads once sent, but 16 px on phones, as inputs are, so
            // Safari doesn't zoom in on focus.
            "block min-h-44 w-full bg-transparent px-4 py-3 text-base outline-none md:text-message",
            size === "grow" && "field-sizing-content max-h-[60svh] resize-y",
            size === "fill" && "flex-1 resize-none",
            // No minimum height, which would keep it past the rows' end below
            // a short text as a phone's keyboard opens. A browser without
            // field-sizing keeps it: there the text area could shrink to two
            // lines.
            size === "fill-grow" &&
              "field-sizing-content grow resize-none supports-[field-sizing:content]:min-h-0",
          )}
        />
      )}
    </RowFrame>
  );
}

/**
 * RowFrame renders the current field as one row of the message editor: the
 * row children returns from the field's control props and a function that
 * sets its value, then description and the field's errors under the value.
 * divider "none" leaves out the hairline under the row, e.g. for the
 * message, which the editor's bar edges. height "fill" makes the row take
 * the height its editor has left, e.g. the message in the compose window;
 * "fill-grow" lets it grow past that, its error staying in sight above the
 * bar while the editor's rows scroll.
 */
function RowFrame<T>({
  description,
  divider = "below",
  height = "content",
  children,
}: {
  description?: string;
  divider?: "below" | "none";
  height?: "content" | "fill" | "fill-grow";
  children: (control: ControlProps<T>, change: (value: T) => void) => ReactNode;
}): ReactElement {
  return (
    <FieldRoot<T>
      description={description}
      className={cn(
        "@container",
        divider === "below" && "border-b",
        // No min-h-0: shorter than its text area, the row would let it stick
        // out over its own error, and a scroll to the row would stop short
        // of that error. The editor scrolls.
        height !== "content" && "flex flex-1 flex-col",
      )}
    >
      {({ control, change, descriptionId, errorId, errors }) => (
        <>
          {children(control, change)}
          {description && (
            // An address in the note, e.g. one that needs reconnecting, breaks
            // anywhere rather than run past the card.
            <p
              id={descriptionId}
              className={cn(underValueClass, "text-snippet wrap-anywhere text-muted-foreground")}
            >
              {description}
            </p>
          )}
          {control["aria-invalid"] && (
            // An error naming a long value, e.g. an address, breaks anywhere
            // rather than run past the card.
            <div
              className={cn(
                underValueClass,
                "min-w-0 wrap-anywhere",
                height === "fill-grow" && "sticky bottom-0 bg-background",
              )}
            >
              <ErrorLine id={errorId} errors={errors} />
            </div>
          )}
        </>
      )}
    </FieldRoot>
  );
}

/**
 * FieldFrame renders the current field's label, description, the control
 * children returns from its props and a function that sets the field's
 * value, the field's errors under it, and the label's action. Every stacked
 * field kind renders through it; a message editor's rows render through
 * RowFrame.
 */
function FieldFrame({
  label,
  description,
  describedBy,
  optional,
  labelAction,
  children,
}: FieldProps & {
  describedBy?: string | undefined;
  children: (control: ControlProps<string>, change: (value: string) => void) => ReactNode;
}): ReactElement {
  return (
    <FieldRoot<string>
      as={Field}
      description={description}
      describedBy={describedBy}
      // With an action, a two-column grid puts it at the end of the label's
      // line while it comes after the control in the page, so Tab goes
      // field, then action: typing an email, Tab, then a password reaches
      // the password, not "Forgot password?" (WCAG 2.4.3 Focus Order).
      // Narrower than 14rem, e.g. on a phone with text at 200%, the action
      // would leave the label no room, so it stays where the page has it,
      // under the control (WCAG 1.4.4 Resize Text).
      className={cn(
        labelAction &&
          "@container grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 *:col-span-2",
      )}
    >
      {({ control, change, descriptionId, errorId, errors }) => {
        const fieldLabel = (
          <FieldLabel htmlFor={control.id}>
            {label}
            {optional && <span className="font-normal text-muted-foreground">{" (optional)"}</span>}
          </FieldLabel>
        );
        return (
          <>
            {labelAction ? <div className="@min-[14rem]:col-span-1">{fieldLabel}</div> : fieldLabel}
            {description && <FieldDescription id={descriptionId}>{description}</FieldDescription>}
            {children(control, change)}
            {control["aria-invalid"] && <ErrorLine id={errorId} errors={errors} />}
            {labelAction && (
              <div className="@min-[14rem]:col-span-1 @min-[14rem]:col-start-2 @min-[14rem]:row-start-1 @min-[14rem]:justify-self-end">
                {labelAction}
              </div>
            )}
          </>
        );
      }}
    </FieldRoot>
  );
}
