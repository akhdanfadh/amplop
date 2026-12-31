import { RouterProvider } from "@tanstack/react-router";
import { Profiler, useLayoutEffect, type ReactElement } from "react";
import { expect, it, vi } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { appRouter } from "@/test/app-router";
import { conversation, listedAccount, mailApi } from "@/test/mail-api";
import { held } from "@/test/server";
import { twoFrames } from "@/test/wait";
import { runAction } from "./actions";
import { useActedRows } from "./acted-rows";
import { mailData, toConversation, type Conversation, type Conversations } from "./mail-data";

/**
 * Subjects shows the subjects of loaded, rows of the Inbox, as useActedRows
 * has them, and runs onDrawn, if given, as it is first drawn, before React lets
 * it listen to changes.
 */
function Subjects({
  loaded,
  conversations,
  onDrawn,
}: {
  loaded: readonly Conversation[];
  conversations: Conversations;
  onDrawn?: () => void;
}): ReactElement {
  const rows = useActedRows(loaded, { complete: true, conversations, place: "inbox" });
  // oxlint-disable-next-line react-hooks/exhaustive-deps -- once, as it is first drawn.
  useLayoutEffect(() => onDrawn?.(), []);
  return <output aria-label="Subjects">{rows.map((row) => row.subject).join(", ")}</output>;
}

it("shows an action that ran just as the list was first drawn", async () => {
  // Given
  const api = mailApi([conversation(2), conversation(1)], [listedAccount(1, "ana@example.com")]);
  const router = await appRouter("/mail/inbox", api.server);
  await render(<RouterProvider router={router} />);
  await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
  const client = router.options.context.queryClient;
  const { conversations, placeCounts } = mailData(client);
  const ids = [conversation(1).id];
  // The answer would tell of the row once more.
  const answer = held();
  api.server.on("POST", "/api/v0/conversations/actions", async (_, earlier) => {
    await answer.promise;
    return earlier();
  });

  // When
  await render(
    <Subjects
      loaded={[...conversations.values()]}
      conversations={conversations}
      onDrawn={() =>
        void runAction({ client, conversations, placeCounts }, { action: "archive", ids })
      }
    />,
  );

  // Then
  await expect
    .element(page.getByRole("status", { name: "Subjects" }))
    .toHaveTextContent("Subject 2");
  answer.resolve();
});

it("draws nothing again as other mail changes, though one of its rows has a new reply", async () => {
  // Given rows as they were before the newer one's reply, and a third conversation.
  const inbox = [3, 2, 1].map((n) => conversation(n));
  const api = mailApi(inbox, [listedAccount(1, "ana@example.com")]);
  const router = await appRouter("/mail/inbox", api.server);
  await render(<RouterProvider router={router} />);
  await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
  const client = router.options.context.queryClient;
  const { conversations, placeCounts } = mailData(client);
  const before = toConversation(conversation(2, { date: conversation(1).date }));
  const loaded = [before, toConversation(inbox[2])];
  const onRender = vi.fn<() => void>();
  await render(
    <Profiler id="rows" onRender={onRender}>
      <Subjects loaded={loaded} conversations={conversations} />
    </Profiler>,
  );
  await twoFrames();
  onRender.mockClear();

  // When
  await runAction(
    { client, conversations, placeCounts },
    { action: "star", ids: [conversation(3).id] },
  );

  // Then
  expect(conversations.get(conversation(3).id)?.starred).toBe(true);
  await twoFrames();
  expect(onRender).not.toHaveBeenCalled();
});
