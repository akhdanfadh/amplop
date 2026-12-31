-- +goose Up
-- A row: this member was here when the database was last restored. The
-- restore's times are in database_generation.
CREATE TABLE restore_notices (
    user_id      bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    -- The email about that restore: unsent (none is on its way, e.g. since the
    -- mail server refused it), waiting (a job sends it), or sent.
    email        text NOT NULL DEFAULT 'unsent' CHECK (email IN ('unsent', 'waiting', 'sent')),
    -- When they dismissed the banner about it. NULL: not yet.
    dismissed_at timestamptz
);

-- +goose Down
DROP TABLE restore_notices;
