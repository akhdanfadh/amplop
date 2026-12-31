import { onlineManager } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { MessageContent } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { boxOf } from "@/test/layout";
import { conversation, listedAccount, mailApi, message, outgoingMessage } from "@/test/mail-api";
import { data, held, problem, type Path } from "@/test/server";
import { doubleTextSize } from "@/test/text-size";
import { fullSize, narrowestWidth, railSize } from "@/test/viewport";
import { repeatUntil } from "@/test/wait";

const lunch = conversation(1);
const conversationPath = `/mail/inbox/${lunch.id}`;
const text: MessageContent = {
  remote: "none",
  attachments: [],
  bodies: [
    {
      partId: "0",
      type: "text",
      text: "At noon?",
      clipped: false,
      remoteUrl: null,
      url: "/api/v0/messages/m/parts/0",
    },
  ],
};
const waits = "Tries again when you're back online.";
const sent = outgoingMessage({ status: "sent", outstanding: false });

/**
 * retries returns every Try again on the page.
 */
const retries = (name = "Try again") => page.getByRole("button", { name, exact: true });

/**
 * retry returns the last Try again: beside an open message, the Outbox's
 * list can fail too.
 */
const retry = (name?: string) => retries(name).last();

/**
 * spinner returns the spinner of the last Try again, seen or not.
 */
function spinner(): SVGElement {
  const drawn = retry("Trying again...").element().querySelector("svg");
  if (!drawn) throw new Error("no spinner");
  return drawn;
}

const subject = () => page.getByRole("heading", { level: 2, name: lunch.subject });

/**
 * Each place whose first read can fail, by the read, the address, and what
 * takes focus once the read works. failures is how many parts of the page
 * show the failure, one when left out. newWords is what the member searches
 * for once the address has shown its results: that search then fails.
 */
const places = [
  {
    place: "a place's list",
    path: "/api/v0/conversations",
    address: "/mail/inbox",
    home: () => page.getByRole("row", { name: new RegExp(`${lunch.subject},`) }),
  },
  {
    place: "a search",
    path: "/api/v0/conversations/search",
    address: `/mail/search?q=Subject`,
    home: () => page.getByRole("row", { name: new RegExp(lunch.subject) }),
  },
  {
    place: "the Outbox",
    path: "/api/v0/outgoing-messages",
    address: "/mail/outbox",
    home: () => page.getByRole("row", { name: new RegExp(sent.subject) }),
  },
  {
    place: "a new search after another",
    path: "/api/v0/conversations/search",
    address: "/mail/search?q=Subject",
    newWords: lunch.subject,
    home: () => page.getByRole("row", { name: new RegExp(lunch.subject) }),
  },
  {
    place: "a message from amplop",
    path: "/api/v0/outgoing-messages/{id}",
    address: `/mail/outbox/${sent.id}`,
    home: () => page.getByRole("heading", { level: 2, name: sent.subject }),
  },
  {
    place: "a conversation",
    path: "/api/v0/conversations/{id}",
    address: conversationPath,
    from: "list",
    home: subject,
  },
  {
    place: "a conversation's accounts",
    path: "/api/v0/connected-accounts",
    address: conversationPath,
    failures: 2,
    home: subject,
  },
  {
    place: "a message's text",
    path: "/api/v0/messages/{id}/content",
    address: conversationPath,
    home: () => page.getByRole("button", { name: "Fold the message from Bo Tan" }),
  },
  {
    place: "two-factor authentication in Security",
    path: "/api/v0/totp",
    address: "/settings/security",
    home: () => page.getByRole("heading", { name: "Two-factor authentication" }),
  },
  {
    place: "the signed-in browsers",
    path: "/api/v0/sessions",
    address: "/settings/security",
    home: () => page.getByRole("heading", { name: "Signed-in browsers" }),
  },
  {
    place: "the sidebar's accounts",
    path: "/api/v0/connected-accounts",
    address: "/mail/outbox",
    home: () => page.getByRole("button", { name: "Collapse sidebar" }),
  },
  {
    place: "a new message",
    path: "/api/v0/connected-accounts",
    address: "/compose",
    failures: 2,
    home: () =>
      page.getByRole("region", { name: "New message" }).getByRole("button", { name: /From/ }),
  },
  {
    place: "an open message's status",
    path: "/api/v0/outgoing-messages",
    address: `/mail/outbox/${sent.id}`,
    failures: 2,
    home: () => page.getByRole("heading", { level: 2, name: sent.subject }),
  },
  {
    place: "Register",
    path: "/api/v0/registration",
    address: "/register",
    home: () => page.getByRole("heading", { level: 1 }),
    signedOut: true,
  },
] satisfies {
  place: string;
  path: Path;
  address: string;
  from?: "list";
  newWords?: string;
  failures?: number;
  signedOut?: true;
  home: () => ReturnType<typeof page.getByRole>;
}[];

/**
 * Place is one of places.
 */
type Place = (typeof places)[number] & { newWords?: string };

/**
 * rowsShown waits until a list shows its first row.
 */
const rowsShown = () => expect.element(page.getByRole("row").first()).toBeVisible();

/**
 * open renders the app at one of places with its read failing, and focuses
 * its Try again; answer then says how the read answers, once let.
 */
async function open(one: Place) {
  await page.viewport(fullSize.width, fullSize.height);
  const { messages, server } = mailApi([lunch], [listedAccount(1, "ana@example.com")]);
  messages[lunch.id] = [message(lunch)];
  server.on("GET", "/api/v0/messages/{id}/content", () => data(text));
  server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [sent] }));
  server.on("GET", "/api/v0/outgoing-messages/{id}", () => data(sent));
  server.on("GET", "/api/v0/sessions", () =>
    data({ sessions: [], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
  );
  server.on("GET", "/api/v0/totp", () =>
    data({ status: "off", backupCodesLeft: 0, backupCodesWaiting: false, offered: true }),
  );
  let works = "newWords" in one;
  let wait: Promise<void> | undefined;
  server.on("GET", one.path, async (_, earlier) => {
    const answer = works;
    await wait;
    return answer ? earlier() : problem(500, "/api/v0/problems/internal-error");
  });
  if ("signedOut" in one) server.session = undefined;
  const router = await appRouter("from" in one ? "/mail/inbox" : one.address, server);
  await render(<RouterProvider router={router} />);
  if ("from" in one) await userEvent.click(places[0].home());
  if (one.newWords !== undefined) {
    await rowsShown();
    works = false;
    await userEvent.fill(page.getByRole("searchbox", { name: "Search mail" }), one.newWords);
    // It searches at once, without the wait typing has.
    await userEvent.keyboard("{Enter}");
  }
  // All of them: one part of the page can show it before another.
  await expect.poll(() => retries().elements()).toHaveLength(one.failures ?? 1);
  retry().element().focus();
  return (next: { works: boolean; wait?: Promise<void> }) => {
    ({ works, wait } = next);
  };
}

describe("Try again on a first read that failed", () => {
  it.each(places)("in $place keeps focus while it reads, and when it fails again", async (one) => {
    // Given
    const answer = await open(one);
    const read = held();
    answer({ works: false, wait: read.promise });

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(retry("Trying again...")).toHaveFocus();
    await expect.element(spinner()).toBeVisible();
    // The failure stands alone: only a first load says that it loads.
    expect(page.getByText(/^(Loading|Checking)\b/).elements()).toHaveLength(0);
    read.resolve();
    await expect.element(retry()).toHaveFocus();
  });

  it.each(places)("in $place gives focus to what it read", async (one) => {
    // Given
    const answer = await open(one);
    answer({ works: true });

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(one.home()).toHaveFocus();
    await expect.element(retry()).not.toBeInTheDocument();
  });

  // The list of a place knows by itself that it waits, any other read by
  // useReadFailure.
  it.each([places[0], places[2]])(
    "in $place says when it tries again while it waits for the connection",
    async (one) => {
      // Given
      const answer = await open(one);
      answer({ works: true });
      onlineManager.setOnline(false);

      // When
      await userEvent.keyboard("{Enter}");

      // Then
      await expect.element(retry(waits)).toHaveFocus();
      onlineManager.setOnline(true);
      await expect.element(one.home()).toHaveFocus();
    },
  );

  it("says when it tries again where a refresh nobody asked for waits", async () => {
    // Given
    const accounts = places.find(({ place }) => place === "the sidebar's accounts");
    if (!accounts) throw new Error("no such place");
    const answer = await open(accounts);
    answer({ works: true });
    onlineManager.setOnline(false);

    // When: TanStack Query reads again as the tab comes back to the front.
    document.dispatchEvent(new Event("visibilitychange"));

    // Then
    await expect.element(retry(waits)).toHaveFocus();
    onlineManager.setOnline(true);
    await expect.element(accounts.home()).toHaveFocus();
  });

  it("never says that older conversations failed", async () => {
    // Given
    const answer = await open(places[0]);
    answer({ works: true });
    // Every text put in the page, also one gone again before it is painted.
    const drawn: string[] = [];
    const recorder = new MutationObserver((changes) => {
      for (const { addedNodes } of changes)
        for (const node of addedNodes) drawn.push(node.textContent ?? "");
    });
    recorder.observe(document.body, { childList: true, subtree: true });

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(places[0].home()).toHaveFocus();
    recorder.disconnect();
    expect(drawn.join("\n")).toContain(lunch.subject);
    expect(drawn.join("\n")).not.toContain("Couldn't load older conversations.");
  });

  it("shows the next conversation loading, not the last one's failure", async () => {
    // Given
    const next = conversation(2);
    const { messages, server } = mailApi([lunch, next], [listedAccount(1, "ana@example.com")]);
    messages[next.id] = [message(next)];
    const read = held();
    server.on("GET", "/api/v0/conversations/{id}", async ({ params }, earlier) => {
      if (params.id === lunch.id) return problem(500, "/api/v0/problems/internal-error");
      await read.promise;
      return earlier();
    });
    const router = await appRouter("/mail/inbox", server);
    await render(<RouterProvider router={router} />);
    await userEvent.click(page.getByRole("row", { name: /Subject 1,/ }));
    await expect.element(retry()).toBeVisible();

    // When
    await userEvent.click(page.getByRole("row", { name: /Subject 2,/ }));

    // Then
    await expect.element(page.getByText("Loading messages...")).toBeVisible();
    expect(page.getByRole("button", { name: /^Try/ }).query()).toBeNull();
    read.resolve();
  });
});

/**
 * Each list whose older rows can fail, by its address and its read.
 */
const lists = [
  { list: "a place's list", address: "/mail/inbox", path: "/api/v0/conversations" },
  {
    list: "a search",
    address: "/mail/search?q=Subject",
    path: "/api/v0/conversations/search",
  },
] as const;

/**
 * openOlder renders the app at one of lists, whose older rows failed, and
 * focuses their Try again. It returns the last row shown; the next read of
 * older rows works, once wait has ended.
 */
async function openOlder({ address, path }: (typeof lists)[number], wait?: Promise<void>) {
  const rows = Array.from({ length: 120 }, (_, n) => conversation(n));
  const { server } = mailApi(rows, [listedAccount(1, "ana@example.com")]);
  let fails = true;
  server.on("GET", path, async ({ url }, earlier) => {
    if (!url.searchParams.has("before") && (url.searchParams.get("page") ?? "1") === "1")
      return earlier();
    if (fails) return problem(500, "/api/v0/problems/internal-error");
    await wait;
    return earlier();
  });
  const router = await appRouter(address, server);
  await render(<RouterProvider router={router} />);
  await expect.element(page.getByRole("row").first()).toBeVisible();
  page.getByRole("row").first().element().focus();
  await repeatUntil(
    () => userEvent.keyboard("{End}"),
    () => expect(retry().query()).not.toBeNull(),
  );
  // The first page's last row: scrolling there ends after the press.
  const last = page.getByRole("row").last();
  await expect.element(last).toHaveAttribute("aria-rowindex", "50");
  retry().element().focus();
  fails = false;
  return last;
}

/**
 * gridHoldsFocus waits until focus is on one of the list's rows.
 */
const gridHoldsFocus = () => expect.element(page.getByRole("grid")).toContainFocus();

describe("Try again on older conversations that failed", () => {
  it.each(lists)("in $list keeps the rows and focus while it reads", async (one) => {
    // Given
    const read = held();
    const last = await openOlder(one, read.promise);

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(retry("Trying again...")).toHaveFocus();
    await expect.element(spinner()).toBeVisible();
    await expect.element(last).toHaveAttribute("aria-rowindex", "50");
    read.resolve();
    await expect.element(retry("Trying again...")).not.toBeInTheDocument();
    await gridHoldsFocus();
  });

  it.each(lists)(
    "in $list says when it tries again while it waits for the connection",
    async (one) => {
      // Given
      await openOlder(one);
      onlineManager.setOnline(false);

      // When
      await userEvent.keyboard("{Enter}");

      // Then
      await expect.element(retry(waits)).toHaveFocus();
      onlineManager.setOnline(true);
      await expect.element(retry(waits)).not.toBeInTheDocument();
      await gridHoldsFocus();
    },
  );

  it.each(lists)("in $list keeps Try again in a narrow window with large text", async (one) => {
    // Given
    await openOlder(one);

    // When
    await page.viewport(narrowestWidth, railSize.height);
    doubleTextSize();

    // Then
    await expect.poll(() => boxOf(retry()).right).toBeLessThanOrEqual(innerWidth);
  });

  it("in a list works when an archive could not bring the next row", async () => {
    // Given
    const rows = Array.from({ length: 120 }, (_, n) => conversation(n));
    const api = mailApi(rows, [listedAccount(1, "ana@example.com")]);
    const router = await appRouter("/mail/inbox", api.server);
    await render(<RouterProvider router={router} />);
    const top = page.getByRole("row", { name: /Subject 119,/ });
    await expect.element(top).toBeVisible();
    api.failOlder = 500;
    // By keyboard: the row's actions show on hover, which a still pointer misses.
    top.element().focus();
    await repeatUntil(
      () => userEvent.keyboard("{ArrowRight}"),
      () => expect(top.getByRole("button", { name: "Archive" }).element()).toHaveFocus(),
    );
    await userEvent.keyboard("{Enter}");
    await expect.element(top).not.toBeInTheDocument();
    await expect.element(retry()).toBeVisible();
    api.failOlder = undefined;

    // When
    await userEvent.click(retry());

    // Then
    await expect.element(retry("Trying again...")).not.toBeInTheDocument();
    await expect.element(retry()).not.toBeInTheDocument();
    await expect.element(page.getByRole("row", { name: /Subject 118,/ })).toBeVisible();
  });

  it("in a list drops a conversation that has gone meanwhile", async () => {
    // Given
    const rows = Array.from({ length: 120 }, (_, n) => conversation(n));
    const api = mailApi(rows, [listedAccount(1, "ana@example.com")]);
    const router = await appRouter("/mail/inbox", api.server);
    await render(<RouterProvider router={router} />);
    const gone = page.getByRole("row", { name: /Subject 118,/ });
    await expect.element(gone).toBeVisible();
    api.failOlder = 500;
    page.getByRole("row").first().element().focus();
    await repeatUntil(
      () => userEvent.keyboard("{End}"),
      () => expect(retry().query()).not.toBeNull(),
    );
    api.failOlder = undefined;
    api.conversations = api.conversations.filter((row) => row.id !== conversation(118).id);

    // When
    await userEvent.click(retry());

    // Then
    await expect.element(retry()).not.toBeInTheDocument();
    page.getByRole("row").first().element().focus();
    await userEvent.keyboard("{Home}");
    await expect.element(page.getByRole("row", { name: /Subject 119,/ })).toBeVisible();
    await expect.element(gone).not.toBeInTheDocument();
  });
});
