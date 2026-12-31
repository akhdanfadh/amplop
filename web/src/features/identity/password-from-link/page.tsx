import { useState, type ReactElement } from "react";
import { Link, useNavigate, type HistoryState } from "@tanstack/react-router";
import { signInAsked } from "@/features/identity/auth/search";
import { textLinkClass } from "@/components/link-style";
import { OutcomeLinks, type OutcomeLink } from "@/components/outcome-links";
import { SignedOutPage } from "@/components/signed-out-page";
import type { Ended } from "./end";
import { PasswordFromLinkForm, type FormWords, type LinkOperation } from "./form";

const askForNewLink = "Ask for a new link";
const signInLink: OutcomeLink = { ...signInAsked, label: "Sign in" };

/**
 * What the page says that differs between the links: title and lead over the
 * form, note before it, noLinkLead when the page opened without a link, and
 * the form's own words.
 */
type PageWords = {
  title: string;
  lead: string;
  note: string;
  noLinkLead: string;
  form: FormWords;
};

/**
 * PasswordFromLinkPage is the page of an emailed link that sets an
 * account's password, e.g. a sign-up link: the form, then sign-in, or the
 * page's end once no try with the link can work. secret is the link's; an
 * empty one shows how to get a link. operation is what the link does.
 * newLinkPage is where a visitor asks for another link, and signInState
 * returns what sign-in is told of the account with an email, e.g. that it
 * was created. instead, when given, stands in place of the form, e.g. while
 * no password would be taken: a SignedOutPage, so the card stays as the form
 * comes, and its step changes.
 *
 * DESIGN: the page keeps the end of one link, so the page that draws it is
 * keyed by the secret (useLinkSecret).
 */
export function PasswordFromLinkPage({
  secret,
  operation,
  newLinkPage,
  signInState,
  words,
  instead,
}: {
  secret: string;
  operation: LinkOperation;
  newLinkPage: "/register" | "/forgot-password";
  signInState: (email: string) => HistoryState;
  words: PageWords;
  instead?: ReactElement;
}): ReactElement {
  const navigate = useNavigate();
  const [ended, setEnded] = useState<Ended>();
  const newLink: OutcomeLink = { to: newLinkPage, label: askForNewLink };

  // signIn opens sign-in for email, the account just changed, in place of
  // this page, and resolves once it shows.
  function signIn(email: string): Promise<void> {
    // No session is created, so sign-in fills in the email and says why.
    // Replacing the entry keeps Back from returning to a spent link.
    return navigate({ ...signInAsked, replace: true, state: signInState(email) });
  }

  if (!secret)
    return (
      <SignedOutPage title="Open the link from your email" lead={words.noLinkLead} step="no-link">
        <OutcomeLinks links={[newLink]} />
      </SignedOutPage>
    );

  // No retry with this link can work, so the form goes.
  if (ended)
    return (
      <SignedOutPage title={ended.title} step="ended">
        <p>{ended.message}</p>
        <OutcomeLinks
          links={ended.links.map((link) => (link === "new-link" ? newLink : signInLink))}
        />
      </SignedOutPage>
    );

  if (instead) return instead;

  return (
    <SignedOutPage
      title={words.title}
      lead={words.lead}
      step="form"
      after={
        <p className="text-center text-sm text-muted-foreground">
          {/* The link is exact, as OutcomeLinks' links are. */}
          Link sent to another address?{" "}
          <Link to={newLinkPage} activeOptions={{ exact: true }} className={textLinkClass}>
            {askForNewLink}
          </Link>
        </p>
      }
    >
      <p className="text-muted-foreground">{words.note}</p>
      <PasswordFromLinkForm
        secret={secret}
        operation={operation}
        label={words.title}
        words={words.form}
        onDone={signIn}
        onEnded={setEnded}
      />
    </SignedOutPage>
  );
}
