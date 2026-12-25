-- +goose Up
-- A registration link lets whoever controls an email address choose the
-- password of a new account with it. No account exists until then, so a link
-- holds the email, not a user. Only the secret's SHA-256 hash is kept. Expiry is
-- checked in Go when a link is used.
CREATE TABLE registration_links (
    token_hash bytea PRIMARY KEY,
    email      text NOT NULL CHECK (email = lower(email COLLATE "C")),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX registration_links_expires_at_idx ON registration_links (expires_at);

-- The cleanup job finds expired verification links by this index.
CREATE INDEX email_verification_links_expires_at_idx ON email_verification_links (expires_at);

-- +goose Down
DROP INDEX email_verification_links_expires_at_idx;
DROP TABLE registration_links;
