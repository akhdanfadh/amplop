-- +goose Up
-- One row: which life of the database this is. A restore brings back older
-- rows, so amplop then gives the database a new generation, and what was
-- handed out before it can be told apart.
CREATE TABLE database_generation (
    id          boolean PRIMARY KEY DEFAULT true CHECK (id),
    -- Random, never a counter: one backup restored twice gives two.
    generation  uuid NOT NULL,
    -- When the last restore amplop prepared the database after was
    -- recorded. NULL: none was.
    restored_at timestamptz,
    -- The time the restored data is from: when its newest job run was saved,
    -- which the update after a restore reads. NULL: not known, as the data
    -- held no run or no restore was recorded.
    data_as_of  timestamptz
);
INSERT INTO database_generation (generation) VALUES (gen_random_uuid());

-- A row: the database was restored, and amplop has not prepared it for use
-- yet. At most one, which the always-true key allows.
--
-- Every release from the first on reads this table and refuses to run by
-- it, and an installed release cannot learn another place to look: its name,
-- its columns, and what they mean stay as they are.
CREATE TABLE recorded_restore (
    id          boolean PRIMARY KEY DEFAULT true CHECK (id),
    recorded_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE recorded_restore;
DROP TABLE database_generation;
