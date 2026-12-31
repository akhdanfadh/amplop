-- +goose Up
-- A member's account. Addresses are saved as emailaddress.Parse returns
-- them, ASCII letters lowercased and other letters as typed; under COLLATE
-- "C", lower() changes only A to Z. The length limit repeats Go's, so a
-- write that misses validation cannot exceed it.
CREATE TABLE users (
    id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email             text NOT NULL CHECK (char_length(email) BETWEEN 3 AND 254),
    password_hash     text NOT NULL, -- Argon2id PHC string
    role              text NOT NULL CHECK (role IN ('admin', 'member')),
    created_at        timestamptz NOT NULL,
    email_verified_at timestamptz, -- NULL: the address is not verified
    -- A deactivated account keeps its row, history, and credentials, but
    -- cannot sign in or use a session until an administrator reactivates
    -- it. NULL: the account is active.
    deactivated_at    timestamptz,
    -- The password signs nobody in until it is replaced. NULL: it does.
    password_expired_at timestamptz,
    -- When the account asked amplop not to offer two-factor setup again.
    -- NULL: amplop offers it.
    totp_offer_stopped_at timestamptz,
    CONSTRAINT users_email_key UNIQUE (email),
    CONSTRAINT users_email_lowercase CHECK (email = lower(email COLLATE "C"))
);

-- What mail's queries may know of a member: that the row exists, and
-- whether the member is active. Mail reads and locks a member through this
-- view and names users nowhere. A row lock taken through it locks the
-- member's row in users. PostgreSQL would let a query write through it;
-- the query files' check refuses one.
CREATE VIEW members AS
SELECT id, (deactivated_at IS NULL)::boolean AS active FROM users;

-- A link proves control of the address it was sent to. Only the secret's
-- SHA-256 hash is kept. Expiry is checked in Go when a link is used.
CREATE TABLE transient.email_verification_links (
    token_hash bytea PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    email      text NOT NULL, -- the user's email when the link was sent
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX email_verification_links_user_created_idx ON transient.email_verification_links (user_id, created_at);
-- The cleanup job finds expired links by this index.
CREATE INDEX email_verification_links_expires_at_idx ON transient.email_verification_links (expires_at);

-- A password reset link lets whoever controls a user's verified email choose
-- a new password. Only the secret's SHA-256 hash is kept. Expiry is checked in
-- Go when a link is used.
CREATE TABLE transient.password_reset_links (
    token_hash bytea PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    email      text NOT NULL CHECK (email = lower(email COLLATE "C")), -- the user's email when the link was sent
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX password_reset_links_user_id_idx ON transient.password_reset_links (user_id);
CREATE INDEX password_reset_links_expires_at_idx ON transient.password_reset_links (expires_at);

-- Whether an administrator has opened public registration. The always-true key
-- allows one row. It is created closed, so a new installation starts closed
-- and every writer has a row to lock.
CREATE TABLE registration (
    id   boolean PRIMARY KEY DEFAULT true CHECK (id),
    open boolean NOT NULL DEFAULT false
);
INSERT INTO registration DEFAULT VALUES;

-- A registration link lets whoever controls an email address choose the
-- password of a new account with it. No account exists until then, so a link
-- holds the email, not a user. Only the secret's SHA-256 hash is kept. Expiry is
-- checked in Go when a link is used.
CREATE TABLE transient.registration_links (
    token_hash bytea PRIMARY KEY,
    email      text NOT NULL CHECK (email = lower(email COLLATE "C")),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX registration_links_expires_at_idx ON transient.registration_links (expires_at);

-- +goose Down
DROP TABLE transient.registration_links;
DROP TABLE registration;
DROP TABLE transient.password_reset_links;
DROP TABLE transient.email_verification_links;
DROP VIEW members;
DROP TABLE users;
