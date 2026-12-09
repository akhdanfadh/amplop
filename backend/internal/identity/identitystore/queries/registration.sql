-- name: ReadRegistration :one
-- Registration needs system email settings that passed a test; none saved
-- counts as untested.
SELECT open,
    COALESCE((SELECT tested_at IS NOT NULL FROM system_email), false)::boolean AS system_email_tested
FROM registration;

-- name: LockRegistration :one
-- Serialize writers.
SELECT open FROM registration FOR UPDATE;

-- name: UpdateRegistration :exec
UPDATE registration SET open = @open;

-- name: DeleteExpiredRegistrationLinkBatch :execrows
-- The cleanup job deletes expired links, a batch at a time. Rows a
-- completion holds are left for a later batch instead of waited for.
DELETE FROM registration_links WHERE token_hash IN (
    SELECT expired.token_hash FROM registration_links expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: InsertRegistrationLink :exec
INSERT INTO registration_links (token_hash, email, created_at, expires_at)
VALUES (@token_hash, @email, @created_at, @expires_at);

-- name: DeleteAllRegistrationLinks :exec
DELETE FROM registration_links;

-- name: ReadRegistrationLink :one
SELECT email, created_at, expires_at FROM registration_links
WHERE token_hash = @token_hash;

-- name: LockRegistrationLink :one
SELECT email, created_at, expires_at FROM registration_links
WHERE token_hash = @token_hash FOR UPDATE;

-- name: DeleteRegistrationLinksByEmail :exec
DELETE FROM registration_links WHERE email = @email;

-- name: LockRegistrationAttempts :exec
-- Serialize every registration request: the instance limit counts them all.
SELECT pg_advisory_xact_lock(hashtextextended('amplop.registration-attempt', 0));

-- name: DeleteOldRegistrationAttempts :exec
DELETE FROM registration_attempts WHERE created_at <= @since;

-- name: ListRegistrationAttempts :many
SELECT email, client_prefix, outcome, created_at FROM registration_attempts;

-- name: InsertRegistrationAttempt :exec
INSERT INTO registration_attempts (email, client_prefix, outcome, created_at)
VALUES (@email, @client_prefix, @outcome, @created_at);

-- name: DeleteAllRegistrationAttempts :exec
DELETE FROM registration_attempts;
