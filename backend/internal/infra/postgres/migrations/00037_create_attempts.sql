-- +goose Up
-- One row is one attempt a limit counts. Which keys a limit counts by, and
-- for how long, is the feature's rule; the package attemptstore saves it.
CREATE TABLE attempts (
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
        OR limit_name = 'registration' AND client IS NOT NULL
        OR limit_name = 'reset-request' AND client IS NOT NULL AND subject IS NULL
        OR limit_name IN ('totp', 'send', 'reset-link', 'verification-link') AND subject IS NOT NULL AND client IS NULL
    )
);

CREATE INDEX attempts_subject_idx ON attempts (limit_name, subject, expires_at);
CREATE INDEX attempts_client_idx ON attempts (limit_name, client, expires_at);
-- The cleanup finds expired attempts by this index.
CREATE INDEX attempts_expires_at_idx ON attempts (expires_at);

-- +goose Down
DROP TABLE attempts;
