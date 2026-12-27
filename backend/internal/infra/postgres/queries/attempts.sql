-- name: LockAttempts :exec
-- An advisory lock on key, held until the transaction ends. It also covers a
-- key's first attempt, when there is no row to lock yet.
SELECT pg_advisory_xact_lock(hashtextextended('amplop.attempts:' || @key::text, 0));

-- name: ListSubjectAttempts :many
SELECT created_at FROM transient.attempts
WHERE limit_name = @limit_name AND subject = @subject::text AND expires_at > @now;

-- name: ListClientAttempts :many
SELECT subject, client, created_at, expires_at FROM transient.attempts
WHERE limit_name = @limit_name AND client = @client::text AND expires_at > @now;

-- name: ListLimitAttempts :many
SELECT subject, client, created_at, expires_at FROM transient.attempts
WHERE limit_name = @limit_name AND expires_at > @now;

-- name: InsertAttempt :one
INSERT INTO transient.attempts (limit_name, subject, client, created_at, expires_at)
VALUES (@limit_name, @subject, @client, @created_at, @expires_at)
RETURNING id;

-- name: DeleteAttempt :exec
DELETE FROM transient.attempts WHERE id = @id;

-- name: DeleteSubjectAttempts :exec
DELETE FROM transient.attempts WHERE limit_name = @limit_name AND subject = @subject::text;

-- name: DeleteLimitAttempts :exec
DELETE FROM transient.attempts WHERE limit_name = @limit_name;

-- name: CountAttemptClients :one
SELECT count(DISTINCT counted.client) FROM (
    SELECT attempts.client FROM transient.attempts
    WHERE attempts.limit_name = @limit_name AND attempts.subject = @subject::text AND attempts.expires_at > @now
    LIMIT @at_most) counted;

-- name: DeleteAttempts :many
-- Every attempt but those another transaction is deleting, whether it still
-- counts or not. The answer has, for each limit, how many still counted.
WITH deleted AS (
    DELETE FROM transient.attempts WHERE id IN (SELECT every.id FROM transient.attempts every FOR UPDATE SKIP LOCKED)
    RETURNING attempts.limit_name, attempts.expires_at > @now AS counted)
SELECT deleted.limit_name, count(*) FROM deleted WHERE deleted.counted GROUP BY deleted.limit_name;

-- name: DeleteExpiredAttemptBatch :execrows
-- The cleanup job deletes attempts no limit counts, a batch at a time. Rows
-- another transaction holds are left for a later batch instead of waited
-- for.
DELETE FROM transient.attempts WHERE id IN (
    SELECT expired.id FROM transient.attempts expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);
