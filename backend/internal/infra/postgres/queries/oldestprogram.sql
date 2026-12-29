-- name: GetDatabaseTables :one
-- GetDatabaseTables returns the database's name, and whether it holds the
-- tables oldest_program and recorded_restore and Goose's table of applied
-- migrations. Where no schema of the search path exists, it finds none.
--
-- NOTE: it looks only in the first schema of the path that exists, as Goose
-- does (goose v3.28.0, from its source, not documented): one further down
-- can hold the Goose table of another application, whose migrations are not
-- amplop's.
SELECT
    current_database()::text AS name,
    (to_regclass(quote_ident(current_schema()) || '.oldest_program') IS NOT NULL)::boolean AS has_oldest_program,
    (to_regclass(quote_ident(current_schema()) || '.recorded_restore') IS NOT NULL)::boolean AS has_recorded_restore,
    (to_regclass(quote_ident(current_schema()) || '.' || quote_ident(@goose_table::text)) IS NOT NULL)::boolean AS has_goose_table;

-- name: GetOldestProgram :one
SELECT newest_migration, release FROM oldest_program;

-- name: RaiseOldestProgram :exec
-- RaiseOldestProgram saves the oldest program that may run on the database,
-- and never lowers it: a release that runs amplop migrate on a database a
-- later one updated leaves the row as it is. Of two releases with one
-- newest migration, the row keeps the older: the check compares numbers, so
-- it cannot tell the two apart.
INSERT INTO oldest_program (newest_migration, release)
VALUES (@newest_migration, @release)
ON CONFLICT (id) DO UPDATE
SET newest_migration = excluded.newest_migration, release = excluded.release
WHERE oldest_program.newest_migration < excluded.newest_migration;
