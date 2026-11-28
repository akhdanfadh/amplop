import { http } from "msw";
import type {
  ResponseListedMembers,
  ResponseRegistrationAvailability,
  ResponseRegistrationSettings,
  ResponseSystemEmail,
} from "@/api/generated/model";
import { api, json, readOnly } from "./respond";

// The administrator's settings: members, registration, and system email,
// shown as a small household's amplop would have them, and never saved.

const dayMs = 86_400_000;
const ago = (days: number) => new Date(Date.now() - days * dayMs).toISOString();

export const adminHandlers = [
  http.get(`${api}/members`, () =>
    json<ResponseListedMembers>({
      data: {
        members: [
          {
            allowedActions: [],
            deactivatedAt: null,
            email: "alex@example.com",
            emailVerified: true,
            id: 1,
            joinedAt: ago(400),
            role: "admin",
            totpEnabled: true,
          },
          {
            allowedActions: ["deactivate"],
            deactivatedAt: null,
            email: "maya@example.org",
            emailVerified: true,
            id: 2,
            joinedAt: ago(250),
            role: "member",
            totpEnabled: false,
          },
          {
            allowedActions: ["reactivate"],
            deactivatedAt: ago(20),
            email: "jordan@example.net",
            emailVerified: true,
            id: 3,
            joinedAt: ago(180),
            role: "member",
            totpEnabled: false,
          },
        ],
      },
    }),
  ),
  http.post(`${api}/members/:id/deactivate`, () => readOnly()),
  http.post(`${api}/members/:id/reactivate`, () => readOnly()),

  http.get(`${api}/registration`, () =>
    json<ResponseRegistrationAvailability>({ data: { open: false } }),
  ),
  http.get(`${api}/registration/settings`, () =>
    json<ResponseRegistrationSettings>({
      data: { allowedActions: ["open"], status: "closed", systemEmailTested: true },
    }),
  ),
  http.put(`${api}/registration/settings`, () => readOnly()),

  http.get(`${api}/system-email`, () =>
    json<ResponseSystemEmail>({
      data: {
        settings: {
          fromAddress: "amplop@example.com",
          fromName: "amplop",
          hasPassword: true,
          host: "smtp.example.com",
          port: 587,
          security: "starttls",
          testedAt: ago(30),
          username: "amplop@example.com",
        },
      },
    }),
  ),
  http.put(`${api}/system-email`, () => readOnly()),
  http.post(`${api}/system-email/test-message`, () => readOnly("The demo doesn't send email.")),
];
