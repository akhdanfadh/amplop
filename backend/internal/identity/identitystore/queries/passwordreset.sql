-- name: ReadPasswordResetLink :one
-- With the link's user, so a completion can refuse before it hashes.
SELECT l.user_id, l.email, l.created_at, l.expires_at,
    u.email AS user_email, u.role, (u.deactivated_at IS NOT NULL)::boolean AS deactivated
FROM password_reset_links l
JOIN users u ON u.id = l.user_id
WHERE l.token_hash = @token_hash;

-- name: LockPasswordResetUser :exec
-- The account lock is shared with sign-in, deactivation, and recovery, so a
-- completion and a deactivation each see the other's result.
SELECT id FROM users WHERE id = @user_id FOR UPDATE;

-- name: DeleteUserPasswordResetLinks :execrows
DELETE FROM password_reset_links WHERE user_id = @user_id;

-- name: LockPasswordResetAccount :one
-- The account lock serializes one account's requests, so the email limits
-- count every link, and orders a request with completions and deactivations.
SELECT id, email, role, (email_verified_at IS NOT NULL)::boolean AS verified,
    (deactivated_at IS NOT NULL)::boolean AS deactivated
FROM users WHERE id = @id FOR UPDATE;

-- name: InsertPasswordResetLink :exec
INSERT INTO password_reset_links (token_hash, user_id, email, created_at, expires_at)
VALUES (@token_hash, @user_id, @email, @created_at, @expires_at);

-- name: DeleteExpiredPasswordResetLinkBatch :execrows
-- The cleanup job deletes expired links, a batch at a time. Rows a request
-- or completion holds are left for a later batch instead of waited for.
DELETE FROM password_reset_links WHERE token_hash IN (
    SELECT expired.token_hash FROM password_reset_links expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: ReadPasswordChangedNotice :one
-- The notice reads the address when it runs, which can be long after the
-- reset. FOR SHARE waits for a deactivation that holds the row, so the
-- flag is read after it, before mail goes out.
SELECT email, (deactivated_at IS NULL)::boolean AS active FROM users WHERE id = @id
FOR SHARE;

-- name: LockPasswordResetClient :exec
-- Serializes one client's requests, so the client limit counts every one.
-- It also covers the first request, when there is no row to lock yet.
SELECT pg_advisory_xact_lock(hashtextextended('amplop.password-reset:' || @client_prefix::text, 0));

-- name: ListPasswordResetClientAttempts :many
-- The client's requests within the longest window; the cleanup deletes
-- older ones.
SELECT created_at FROM password_reset_attempts
WHERE client_prefix = @client_prefix AND created_at > @since;

-- name: ReadPasswordResetUserID :one
-- The ID of the account with the email, if any. A request runs it for
-- every address, so its answer takes the same work either way.
SELECT id FROM users WHERE email = @email;

-- name: InsertPasswordResetAttempt :one
INSERT INTO password_reset_attempts (client_prefix, created_at)
VALUES (@client_prefix, @created_at)
RETURNING id;

-- name: ListPasswordResetUserAttempts :many
-- The times links were saved for the user, within the longest window.
SELECT linked_at::timestamptz FROM password_reset_attempts
WHERE user_id = @user_id AND linked_at > @since;

-- name: MarkPasswordResetAttemptLink :execrows
-- Marks the request's attempt with its first link. A later link for it, or
-- one whose attempt the cleanup already deleted, matches no row and gets
-- its own with InsertPasswordResetLinkAttempt.
UPDATE password_reset_attempts SET user_id = @user_id, linked_at = @linked_at
WHERE id = @id AND linked_at IS NULL;

-- name: InsertPasswordResetLinkAttempt :exec
-- Counts one more link for the account, with no client.
INSERT INTO password_reset_attempts (user_id, linked_at, created_at)
VALUES (@user_id, @linked_at, @linked_at);

-- name: DeleteOldPasswordResetAttemptBatch :execrows
-- The cleanup job deletes attempts no limit counts, a batch at a time: a
-- row counts toward a limit until both its times are at or before since.
-- Rows a request holds are left for a later batch instead of waited for.
DELETE FROM password_reset_attempts WHERE id IN (
    SELECT old.id FROM password_reset_attempts old
    WHERE old.created_at <= @since AND (old.linked_at IS NULL OR old.linked_at <= @since)
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);
