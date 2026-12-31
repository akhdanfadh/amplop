import { describe, expect, it } from "vite-plus/test";
import { PasswordSchema } from "./schema";

describe("the password check", () => {
  it("refuses more than the server reads", () => {
    expect(PasswordSchema.safeParse({ currentPassword: "p".repeat(129) }).success).toBe(false);
  });
});
