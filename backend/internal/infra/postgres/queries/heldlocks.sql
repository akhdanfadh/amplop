-- name: SetKeepalives :exec
-- SetKeepalives sets how fast PostgreSQL ends the session of a client that
-- vanished: it probes a silent client after 20 seconds, then every 5, and ends
-- the session after 3 unanswered probes, or once data it sent stays
-- unacknowledged for 35 seconds. set_config with false is SET for the session.
--
-- The 35 seconds are set only on Linux: on a system without TCP_USER_TIMEOUT,
-- tcp_user_timeout "must be zero"
-- (https://www.postgresql.org/docs/18/runtime-config-connection.html). So on
-- macOS and a BSD a session whose machine vanished before it acknowledged data
-- can last about a quarter of an hour, and with it the lock it holds: a
-- worker's name, the copy lock, or the migration lock.
SELECT
    set_config('tcp_keepalives_idle', '20', false),
    set_config('tcp_keepalives_interval', '5', false),
    set_config('tcp_keepalives_count', '3', false),
    set_config('tcp_user_timeout', CASE WHEN version() LIKE '%linux%' THEN '35s' ELSE '0' END, false);

-- name: TryLockSession :one
-- TryLockSession takes the session's advisory lock on key without waiting,
-- shared or alone, and returns whether it got it.
SELECT CASE WHEN @shared::boolean THEN pg_try_advisory_lock_shared(hashtextextended(@key::text, 0))
    ELSE pg_try_advisory_lock(hashtextextended(@key::text, 0)) END::boolean AS locked;

-- name: UnlockSession :exec
-- UnlockSession lets go of the session's advisory lock on key, which it
-- holds shared or alone.
SELECT CASE WHEN @shared::boolean THEN pg_advisory_unlock_shared(hashtextextended(@key::text, 0))
    ELSE pg_advisory_unlock(hashtextextended(@key::text, 0)) END;
