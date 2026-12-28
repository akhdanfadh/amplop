-- +goose Up
-- The oldest program that may run on this database, in at most one row,
-- which the always-true key allows. A program stands for the release it was
-- built as. No row: no release has finished updating this database yet.
--
-- Every release from the first on reads this table and refuses to run by
-- it, and an installed release cannot learn another place to look: its name,
-- its columns, and what they mean stay as they are.
CREATE TABLE oldest_program (
    id               boolean PRIMARY KEY DEFAULT true CHECK (id),
    -- A program whose newest migration has a lower number refuses to run.
    newest_migration bigint NOT NULL CHECK (newest_migration >= 0),
    -- The release to use instead, e.g. v0.2.0, which the refusal names.
    -- NULL: none was published before the one that wrote the row.
    release          text CHECK (release <> ''),
    -- The refusal prints the name, and an installed release cannot learn
    -- other words for a row that has none. The number 0 refuses no program.
    CONSTRAINT oldest_program_named CHECK (release IS NOT NULL OR newest_migration = 0)
);

-- +goose Down
DROP TABLE oldest_program;
