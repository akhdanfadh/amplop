import { describe, expect, it } from "vite-plus/test";
import { ApiError } from "@/api/transport";
import {
  choiceErrorMessage,
  endErrorMessage,
  endQuestion,
  restoredEndQuestion,
  startErrorMessage,
} from "./text";

describe("endQuestion", () => {
  it("says of a maintenance started by hand that everyone comes back", () => {
    // When
    const question = endQuestion();

    // Then
    expect(question.text).toBe(
      "Everyone can use amplop again. Visitors can create member accounts if registration is open.",
    );
    expect(question.reason).toBe("this lets members back in");
  });
});

/**
 * opens is whom the end opens amplop to, with what it says of emails.
 */
const opens = (emails: string) =>
  `amplop opens to everyone who is active in Members, also anyone deactivated after the backup was made, unless you deactivated them again.${emails} Visitors can create member accounts if registration is open.`;
const emailed = opens(" Everyone active is emailed about the restore.");

describe("restoredEndQuestion", () => {
  it.each([
    {
      name: "first that old passwords stop working",
      passwords: "expire",
      text: `Everyone else's old password stops working. When they sign in, amplop offers to email them a link to choose a new one.\n\n${emailed}`,
    },
    {
      name: "first that old passwords keep working",
      passwords: "keep",
      text: `Everyone else's old password keeps working. If someone had replaced theirs, the old one works again, also for anyone else who knows it.\n\n${emailed}`,
    },
    {
      name: "nothing of passwords or emails without members",
      passwords: undefined,
      text: opens(""),
    },
  ] as const)("says $name", ({ passwords, text }) => {
    // When
    const question = restoredEndQuestion(passwords, "2026-11-01T09:00:00Z");

    // Then
    expect(question.text).toBe(text);
    expect(question.reason).toBe("this opens amplop again");
  });
});

describe("choiceErrorMessage", () => {
  it.each([
    {
      name: "a lost answer asks to look which choice is marked",
      err: new ApiError("network", { method: "PUT" }),
      said: "Can't reach amplop. Your choice might not have been saved. Check which one is marked, and choose again if it's wrong.",
    },
    {
      name: "a refusal says that it was not saved, and why",
      err: new ApiError("http", {
        method: "PUT",
        status: 403,
        problem: { detail: "Only administrators can do this." },
      }),
      said: "Couldn't save your choice. Only administrators can do this.",
    },
  ])("$name", ({ err, said }) => {
    // When
    const message = choiceErrorMessage(err);

    // Then
    expect(message).toBe(said);
  });
});

describe("startErrorMessage", () => {
  it.each([
    {
      name: "a lost answer leaves open whether maintenance started",
      err: new ApiError("network", { method: "PUT" }),
      said: "Can't reach amplop. Maintenance might not have started. Try again.",
    },
    {
      name: "a refusal says that it has not started, and why",
      err: new ApiError("http", {
        method: "PUT",
        status: 403,
        problem: { detail: "Only administrators can do this." },
      }),
      said: "Couldn't start maintenance. Only administrators can do this.",
    },
  ])("$name", ({ err, said }) => {
    // When
    const message = startErrorMessage(err);

    // Then
    expect(message).toBe(said);
  });
});

describe("endErrorMessage", () => {
  it.each([
    {
      name: "a lost answer leaves open whether maintenance ended",
      err: new ApiError("network", { method: "PUT" }),
      said: "Can't reach amplop. Maintenance might not have ended. Try again.",
    },
    {
      name: "a refusal says that it has not ended, and why",
      err: new ApiError("http", {
        method: "PUT",
        status: 403,
        problem: { detail: "Only administrators can do this." },
      }),
      said: "Couldn't end maintenance. Only administrators can do this.",
    },
  ])("$name", ({ err, said }) => {
    // When
    const message = endErrorMessage(err);

    // Then
    expect(message).toBe(said);
  });
});
