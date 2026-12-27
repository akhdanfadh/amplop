-- +goose Up
-- A session is one signed-in browser. The public id names it to its owner;
-- token_hash never leaves the server. The id is random, so it reveals
-- nothing about other sessions.
CREATE TABLE transient.sessions (
    token_hash     bytea PRIMARY KEY,
    user_id        bigint NOT NULL REFERENCES users (id),
    created_at     timestamptz NOT NULL,
    last_used_at   timestamptz NOT NULL,
    expires_at     timestamptz NOT NULL,
    -- The device details of the request that created the session.
    user_agent     text CHECK (user_agent <> ''), -- NULL: no header
    signed_in_from inet,
    id             uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE
);

-- Enrollment ends every old session for one user.
CREATE INDEX sessions_user_idx ON transient.sessions (user_id);

-- What mail's queries may know of a session: that it exists. A row lock
-- taken through it locks the session's row in sessions.
CREATE VIEW transient.member_sessions AS
SELECT id FROM transient.sessions;

CREATE TABLE transient.sign_in_challenges (
    token_hash bytea PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    failures   integer NOT NULL DEFAULT 0 CHECK (failures >= 0)
);

-- New password proof can prune only this user's expired challenges.
CREATE INDEX sign_in_challenges_user_expiry_idx
    ON transient.sign_in_challenges (user_id, expires_at);

CREATE TABLE user_totp (
    user_id           bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    key_id            text NOT NULL CHECK (key_id <> ''),
    secret_ciphertext bytea NOT NULL CHECK (octet_length(secret_ciphertext) > 0),
    -- When the enrollment started: Go refuses to finish one some time after.
    started_at        timestamptz NOT NULL,
    -- The public id of the session that started the enrollment, which alone
    -- may continue it. No foreign key: a confirmed factor outlives the
    -- session, and an ended session's id matches no later one.
    session_id        uuid NOT NULL,
    confirmed_at      timestamptz,
    last_step         bigint NOT NULL DEFAULT -1 CHECK (last_step >= -1)
);

CREATE TABLE totp_backup_codes (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id   bigint NOT NULL REFERENCES user_totp (user_id) ON DELETE CASCADE,
    code_hash text NOT NULL CHECK (code_hash <> '')
);

CREATE INDEX totp_backup_codes_user_idx ON totp_backup_codes (user_id);

-- A backup-code set waiting for "I've saved these codes": the hashes that
-- become active and the hash of the one-time token that activates it. At
-- most one per factor.
--
-- For an enrollment's waiting set only, an encrypted copy of its codes to
-- show again. A replacement's set keeps no copy: its codes appear only once.
-- A copy is its key and its ciphertext together, or neither.
CREATE TABLE transient.totp_waiting_backup_codes (
    user_id          bigint PRIMARY KEY REFERENCES user_totp (user_id) ON DELETE CASCADE,
    code_hashes      text[] NOT NULL CHECK (cardinality(code_hashes) > 0),
    token_hash       bytea NOT NULL CHECK (octet_length(token_hash) = 32),
    expires_at       timestamptz NOT NULL,
    key_id           text CHECK (key_id <> ''),
    codes_ciphertext bytea CHECK (octet_length(codes_ciphertext) > 0),
    CHECK ((key_id IS NULL) = (codes_ciphertext IS NULL))
);

-- +goose Down
DROP TABLE transient.totp_waiting_backup_codes;
DROP TABLE totp_backup_codes;
DROP TABLE user_totp;
DROP TABLE transient.sign_in_challenges;
DROP VIEW transient.member_sessions;
DROP TABLE transient.sessions;
