-- +goose Up
-- An event names who did it and which account it was done to; either can be
-- absent, and both only for limits-cleared, system-email-removed,
-- database-restored, maintenance-started, maintenance-ended, and
-- member-passwords-expired, which the host operator does to no one account.
CREATE TABLE audit_events (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    occurred_at    timestamptz NOT NULL,
    action         text NOT NULL,
    target_user_id bigint REFERENCES users (id), -- NULL: no account, e.g. a settings save
    actor_user_id  bigint REFERENCES users (id), -- NULL: the host operator, or someone without a session, e.g. an email verification link holder
    CONSTRAINT audit_events_party
        CHECK (target_user_id IS NOT NULL OR actor_user_id IS NOT NULL OR action IN ('limits-cleared', 'system-email-removed', 'database-restored', 'maintenance-started', 'maintenance-ended', 'member-passwords-expired'))
);

-- One row is one attempt a limit counts. Which keys a limit counts by, and
-- for how long, is the feature's rule; the package attemptstore saves it.
CREATE TABLE transient.attempts (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    limit_name text NOT NULL,
    subject    text CHECK (subject = lower(subject COLLATE "C")), -- an email, or a member's ID
    client     text, -- an IPv4 address or an IPv6 /64, from clientprefix.Parse
    created_at timestamptz NOT NULL,
    -- When no limit counts it any more. A row that never counted would
    -- switch its limit off.
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at),
    -- Each limit's name with the keys it counts by. A row without one would
    -- count for nobody, and its limit would never refuse.
    CONSTRAINT attempts_limit_keys CHECK (
        limit_name = 'sign-in' AND client IS NOT NULL
        OR limit_name = 'reset-request' AND client IS NOT NULL AND subject IS NULL
        OR limit_name IN ('totp', 'send', 'registration', 'reset-link', 'verification-link', 'test-message') AND subject IS NOT NULL AND client IS NULL
    )
);

CREATE INDEX attempts_subject_idx ON transient.attempts (limit_name, subject, expires_at);
CREATE INDEX attempts_client_idx ON transient.attempts (limit_name, client, expires_at);
-- The cleanup finds expired attempts by this index.
CREATE INDEX attempts_expires_at_idx ON transient.attempts (expires_at);

-- +goose Down
DROP TABLE transient.attempts;
DROP TABLE audit_events;
