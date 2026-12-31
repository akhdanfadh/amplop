# Sessions

Package `session` signs people in and keeps their browser sessions.
This file covers what spans more than one file.
Each file's comments cover the rest.

## How a sign-in runs

```mermaid
sequenceDiagram
    participant Browser
    participant API as identityapi
    participant Session as session.Service
    participant Account as account.Service
    participant TOTP as totp
    participant Store as identitystore
    Browser->>API: email and password
    API->>Session: StartSignIn
    Session->>Store: ReserveAttempt
    Note over Store: under the client's lock
    Session->>Account: Authenticate
    Note over Account: the slow password hash, with no lock held
    Session->>Store: GiveBackAttempt, or ReadGuessing if the password was wrong
    Session->>Store: ReadRefusalFacts, for the reason to give, if it was wrong, also when the next step finds so
    Session->>Store: StartSignIn
    Note over Store: under the member's lock: compare the hash again, refuse a deactivated account, a member while amplop is under maintenance, and an expired password, then save a challenge, or a session, which ends the one the request carried
    API-->>Browser: a session cookie, or a challenge cookie
    opt the account has two-factor authentication
        Browser->>API: a code, with the challenge cookie
        API->>Session: CompleteSignIn
        Session->>TOTP: Reserve a code attempt
        Session->>Store: CompleteSignIn
        Note over Store: under the member's lock: read the challenge and the factor
        Session->>TOTP: verify the code
        Note over Store: in the same transaction: use up the code, save a session, and end the session the request carried
        API-->>Browser: a session cookie
    end
```

Finishing a two-factor enrollment takes the same lock: `FinishEnrollment` locks its session and reads the enrollment under it, then confirms the authenticator and replaces every session of the member with a new one, in one transaction of `identitystore`'s `FinishTOTP`.

## Decisions

The password is proved twice.
The hash is slow on purpose, so it runs before the member's lock is taken, and its result is compared with the saved hash again under the lock.
A password replaced in between proves nothing any more.
The rejected choice was to hash under the lock: every sign-in, wrong guesses included, would hold up every other write to that member.

The code step and the enrollment's finish are here, not in `totp`, because each saves a session.
A write that spans features is one storage method, of the feature whose rows it saves, so nothing can leave the code used up without a session, or the authenticator on with the old sessions alive.

A session ends when another takes its place, so a sign-in ends the one whose cookie its request carried only with the step that saves the new one.
Two sign-ins under way at once in one browser each carry the cookie from before, so neither can end the other's session: the browser keeps the cookie of the answer that comes last, and the other session lives until it expires.

The session check and the code step refuse a deactivated account, though deactivating through the API already ends every session and every unfinished sign-in.
It matters only when `deactivated_at` is set straight in the database.
Such a write ends nothing, so the account's sessions work again once it is undone, also in a browser where the member pressed Sign out meanwhile: that is refused before it ends the session, and the browser keeps its cookie.

While amplop is under maintenance, the session check gives a member's session the lowest level a session can have, `access.Session`: it may ask who is signed in and sign out, and nothing else.
Every other operation that needs a session answers it 403 `session-on-hold`, not 401, but for one tagged Redirects, since the session stays and works again once maintenance ends.
The rejected choice was a 401: the web takes one for the end of the session, and would throw away what the member typed.
The code step does not look at maintenance.
A member who was at it as maintenance started gets such a session, and goes on from it afterwards without signing in again.
