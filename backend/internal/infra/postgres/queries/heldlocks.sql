-- name: SetLockKeepalives :exec
-- SetLockKeepalives sets the session's TCP keepalives: PostgreSQL probes a
-- silent client after 20 seconds, then every 5, and ends the session after 3
-- unanswered probes. set_config with false is SET for the session.
SELECT
    set_config('tcp_keepalives_idle', '20', false),
    set_config('tcp_keepalives_interval', '5', false),
    set_config('tcp_keepalives_count', '3', false);

-- name: TryLockSession :one
-- TryLockSession takes the session's advisory lock on key without waiting,
-- and returns whether it got it.
SELECT pg_try_advisory_lock(hashtextextended(@key::text, 0));

-- name: UnlockSession :exec
-- UnlockSession lets go of the session's advisory lock on key.
SELECT pg_advisory_unlock(hashtextextended(@key::text, 0));
