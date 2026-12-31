-- +goose Up
-- Whether amplop is under maintenance, and why: only administrators can then
-- use it, and nobody can register. The always-true key allows one row, created
-- inactive, so every writer has a row to lock.
CREATE TABLE maintenance (
    id     boolean PRIMARY KEY DEFAULT true CHECK (id),
    active boolean NOT NULL DEFAULT false,
    -- Why amplop is under maintenance: an administrator or the operator started
    -- it, or a restore did.
    reason text CHECK (reason IN ('by-hand', 'restore')),
    -- Whether the end of a restore's maintenance leaves members' passwords as
    -- they are.
    keep_passwords boolean NOT NULL DEFAULT false,
    CONSTRAINT maintenance_reason CHECK (active = (reason IS NOT NULL)),
    CONSTRAINT maintenance_keep_passwords CHECK (NOT keep_passwords OR (active AND reason = 'restore'))
);
INSERT INTO maintenance DEFAULT VALUES;

-- +goose Down
DROP TABLE maintenance;
