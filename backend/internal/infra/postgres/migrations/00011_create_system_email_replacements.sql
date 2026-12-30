-- +goose Up
-- A replacement is the system email settings a save replaced, kept until the
-- job that tells the administrators of the change through them has ended, also
-- when its emails failed: the new settings may be someone else's (#361 tracks
-- keeping one to go back to). The save copies them here in its transaction.
-- The job's input holds this row's id, who saved, and when, never the sealed
-- password. Each save has a row of its own, so that a second save does not
-- redirect the first one's email.
--
-- The sealed password is bound to the host, port, and username beside it.
-- Only a copy of system_email's row makes a row, so that table's checks hold
-- here too.
CREATE TABLE system_email_replacements (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    host                text NOT NULL,
    port                integer NOT NULL,
    security            text NOT NULL,
    username            text, -- NULL: no sign-in
    password_key_id     text,
    password_ciphertext bytea,
    from_address        text NOT NULL,
    from_name           text NOT NULL
);

-- +goose Down
DROP TABLE system_email_replacements;
