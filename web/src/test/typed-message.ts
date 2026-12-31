import { page, userEvent } from "vite-plus/test/browser/context";
import { data, type Server } from "./server";
import { outgoingMessage } from "./mail-api";

const created = 201;

/**
 * takesMessages has server save every message it is asked to send, as sent.
 */
export function takesMessages(server: Server): void {
  const saved = outgoingMessage({
    status: "sent",
    sentAt: "2026-11-16T08:00:01Z",
    outstanding: false,
  });
  server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [] }));
  server.on("POST", "/api/v0/outgoing-messages", () => data(saved, created));
  server.on("GET", "/api/v0/outgoing-messages/{id}", () => data(saved));
}

/**
 * typeMessage fills in the open compose window, from ana@example.com, with the
 * subject Lunch.
 */
export async function typeMessage(): Promise<void> {
  await userEvent.click(page.getByRole("button", { name: "Choose an account From", exact: true }));
  await userEvent.click(page.getByRole("option", { name: "ana@example.com" }));
  await userEvent.type(page.getByRole("textbox", { name: "To" }), "ben@example.com,");
  await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
}
