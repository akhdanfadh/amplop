-- name: TryMigrationLock :one
-- TryMigrationLock takes the session's advisory lock with the number lock_id
-- without waiting, and returns whether it got it.
SELECT pg_try_advisory_lock(@lock_id::bigint);

-- name: ReleaseMigrationLock :exec
-- ReleaseMigrationLock lets go of the session's advisory lock with the number
-- lock_id.
SELECT pg_advisory_unlock(@lock_id::bigint);

-- name: SetClientCheck :exec
-- SetClientCheck makes PostgreSQL check every 5 seconds, while it runs a
-- statement of the session, that the client is still connected, and end the
-- statement when it is not. set_config with false is SET for the session.
-- PostgreSQL offers this only on Linux, macOS, illumos, and the BSDs
-- (https://www.postgresql.org/docs/18/runtime-config-connection.html), hence
-- the systems backend/README.md names for its server.
SELECT set_config('client_connection_check_interval', '5s', false);
