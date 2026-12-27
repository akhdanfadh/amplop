-- name: ReadRegistration :one
SELECT open FROM registration;

-- name: LockRegistration :one
-- Completions take turns here, and a save's update of the row waits for them.
SELECT open FROM registration FOR UPDATE;

-- name: UpdateRegistration :exec
UPDATE registration SET open = @open;

-- name: DeleteExpiredRegistrationLinkBatch :execrows
-- The cleanup job deletes expired links, a batch at a time. Rows another
-- transaction holds are left for a later batch instead of waited for.
DELETE FROM transient.registration_links WHERE token_hash IN (
    SELECT expired.token_hash FROM transient.registration_links expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: InsertRegistrationLink :exec
INSERT INTO transient.registration_links (token_hash, email, created_at, expires_at)
VALUES (@token_hash, @email, @created_at, @expires_at);

-- name: DeleteAllRegistrationLinks :exec
DELETE FROM transient.registration_links;

-- name: ReadRegistrationLink :one
SELECT email, created_at, expires_at FROM transient.registration_links
WHERE token_hash = @token_hash;
