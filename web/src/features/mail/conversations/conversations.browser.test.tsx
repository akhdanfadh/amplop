import { testQueryClient } from "@/test/query-client";
import { expect, it } from "vite-plus/test";
import { clearAccountData } from "@/api/account-data";
import { currentMail, mailData } from "./conversations";

it("ends a member's mail with their session", () => {
  const client = testQueryClient();
  const { conversations } = mailData(client);
  expect(currentMail(client)?.conversations).toBe(conversations);

  clearAccountData(client);

  expect(currentMail(client)).toBeUndefined();
  expect(conversations.status).toBe("cleaned-up");
  client.clear();
});
