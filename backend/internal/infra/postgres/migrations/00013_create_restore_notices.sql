-- +goose Up
-- A row: this member was here when the database was last restored. The
-- restore's times are in database_generation.
CREATE TABLE restore_notices (
    user_id      bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    -- When they dismissed the banner about it. NULL: not yet.
    dismissed_at timestamptz
);

-- +goose Down
DROP TABLE restore_notices;
