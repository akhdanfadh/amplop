import * as z from "zod";
import { NewSetup } from "@/api/generated/model";
import { emailAddress } from "@/api/validation";

export const SetupSchema = NewSetup.extend({
  email: emailAddress(NewSetup.shape.email),
  token: NewSetup.shape.token.min(1, { error: "Enter the setup token." }),
  // abort: an empty field is only asked for, not also said to differ.
  confirmPassword: z.string().min(1, { error: "Confirm your password.", abort: true }),
}).refine((value) => value.password === value.confirmPassword, {
  path: ["confirmPassword"],
  error: "Passwords must match.",
});
