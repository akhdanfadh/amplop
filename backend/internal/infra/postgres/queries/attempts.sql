-- name: LockAttempts :exec
-- An advisory lock on key, held until the transaction ends. It also covers a
-- key's first attempt, when there is no row to lock yet.
SELECT pg_advisory_xact_lock(hashtextextended('amplop.attempts:' || @key::text, 0));

-- name: ListSubjectAttempts :many
SELECT created_at FROM attempts
WHERE limit_name = @limit_name AND subject = @subject::text AND expires_at > @now;

-- name: ListClientAttempts :many
SELECT subject, client, created_at, expires_at FROM attempts
WHERE limit_name = @limit_name AND client = @client::text AND expires_at > @now;

-- name: ListLimitAttempts :many
SELECT subject, client, created_at, expires_at FROM attempts
WHERE limit_name = @limit_name AND expires_at > @now;

-- name: InsertAttempt :one
INSERT INTO attempts (limit_name, subject, client, created_at, expires_at)
VALUES (@limit_name, @subject, @client, @created_at, @expires_at)
RETURNING id;

-- name: DeleteAttempt :exec
DELETE FROM attempts WHERE id = @id;

-- name: DeleteSubjectAttempts :exec
DELETE FROM attempts WHERE limit_name = @limit_name AND subject = @subject::text;

-- name: DeleteLimitAttempts :exec
DELETE FROM attempts WHERE limit_name = @limit_name;

-- name: DeleteExpiredAttemptBatch :execrows
-- The cleanup job deletes attempts no limit counts, a batch at a time. Rows
-- another transaction holds are left for a later batch instead of waited
-- for.
DELETE FROM attempts WHERE id IN (
    SELECT expired.id FROM attempts expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);
