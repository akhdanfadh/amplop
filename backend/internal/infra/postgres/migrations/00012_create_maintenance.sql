-- +goose Up
-- Whether amplop is under maintenance: only administrators can then use it,
-- and nobody can register. The always-true key allows one row, created inactive,
-- so every writer has a row to lock.
CREATE TABLE maintenance (
    id     boolean PRIMARY KEY DEFAULT true CHECK (id),
    active boolean NOT NULL DEFAULT false
);
INSERT INTO maintenance DEFAULT VALUES;

-- +goose Down
DROP TABLE maintenance;
