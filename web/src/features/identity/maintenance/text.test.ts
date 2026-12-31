import { describe, expect, it } from "vite-plus/test";
import { ApiError } from "@/api/transport";
import { endErrorMessage } from "./text";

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
