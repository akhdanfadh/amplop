-- name: RecordRestore :exec
INSERT INTO recorded_restore (recorded_at) VALUES (@recorded_at)
ON CONFLICT (id) DO UPDATE SET recorded_at = excluded.recorded_at;

-- name: IsRestoreRecorded :one
SELECT EXISTS (SELECT FROM recorded_restore);

-- name: DeleteRecordedRestore :one
DELETE FROM recorded_restore RETURNING recorded_at;

-- name: RenewDatabaseGeneration :one
UPDATE database_generation SET generation = gen_random_uuid(), restored_at = @restored_at, data_as_of = @data_as_of
RETURNING generation;

-- name: GetLastRestore :one
SELECT restored_at, data_as_of FROM database_generation;

-- name: GetDatabaseGeneration :one
SELECT generation FROM database_generation;
