import { http } from "msw";
import type {
  ResponseCurrentSession,
  ResponseHealthStatus,
  ResponseListedSessions,
  ResponseSetupStatus,
  ResponseTotpStatus,
} from "@/api/generated/model";
import { api, json, readOnly } from "./respond";

// The member's own account: signed in as Alex, an administrator with
// two-factor authentication on, on an amplop that is set up. Sessions,
// two-factor settings, and email verification show and refuse changes.

const hourMs = 3_600_000;
const ago = (hours: number) => new Date(Date.now() - hours * hourMs).toISOString();

const signOutRefused = () =>
  readOnly("The demo stays signed in. Reload the page to start it over.");

// The refusal to sign out another session, or all the others.
const signedInEverywhere = "The demo stays signed in everywhere.";

export const sessionHandlers = [
  http.get(`${api}/health`, () => json<ResponseHealthStatus>({ data: { status: "ok" } })),

  http.get(`${api}/setup`, () => json<ResponseSetupStatus>({ data: { status: "done" } })),

  http.get(`${api}/sessions/current`, () =>
    json<ResponseCurrentSession>({
      data: { email: "alex@example.com", emailVerified: true, role: "admin", totpRequired: false },
    }),
  ),

  http.get(`${api}/sessions`, () =>
    json<ResponseListedSessions>({
      data: {
        sessions: [
          {
            browser: "Chrome",
            current: true,
            id: "b0000000-0000-4000-8000-000000000001",
            lastActiveAt: ago(0),
            os: "macOS",
            signedInAt: ago(30),
            // An address from a range kept for documentation (RFC 5737).
            signedInFrom: "203.0.113.24",
          },
          {
            browser: "Safari",
            current: false,
            id: "b0000000-0000-4000-8000-000000000002",
            lastActiveAt: ago(5),
            os: "iOS",
            signedInAt: ago(200),
            signedInFrom: "198.51.100.7",
          },
        ],
      },
    }),
  ),

  http.delete(`${api}/sessions/current`, signOutRefused),
  http.delete(`${api}/sessions/others`, () => readOnly(signedInEverywhere)),
  http.delete(`${api}/sessions/:id`, () => readOnly(signedInEverywhere)),

  http.get(`${api}/totp`, () =>
    json<ResponseTotpStatus>({
      data: { backupCodesLeft: 8, backupCodesWaiting: false, status: "on" },
    }),
  ),
  http.post(`${api}/totp`, () => readOnly()),
  http.post(`${api}/totp/*`, () => readOnly()),
  http.delete(`${api}/totp/enrollment`, () => readOnly()),

  http.post(`${api}/account/email-verification`, () => readOnly()),
];
