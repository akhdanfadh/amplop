-- name: ReadPasswordResetLink :one
-- With the link's user, so a completion can refuse before it hashes.
SELECT l.user_id, l.email, l.created_at, l.expires_at,
    u.email AS user_email, u.role, (u.deactivated_at IS NOT NULL)::boolean AS deactivated
FROM transient.password_reset_links l
JOIN users u ON u.id = l.user_id
WHERE l.token_hash = @token_hash;

-- name: DeleteUserPasswordResetLinks :execrows
DELETE FROM transient.password_reset_links WHERE user_id = @user_id;

-- name: LockPasswordResetLinks :exec
-- Waits for every transaction that has written a link, and makes later ones
-- wait, while allowing reads.
LOCK TABLE transient.password_reset_links IN SHARE ROW EXCLUSIVE MODE;

-- name: DeletePasswordResetLinks :exec
-- Every account's, under LockPasswordResetLinks, for a recovery that removes
-- the system email settings.
DELETE FROM transient.password_reset_links;

-- name: InsertPasswordResetLink :exec
INSERT INTO transient.password_reset_links (token_hash, user_id, email, created_at, expires_at)
VALUES (@token_hash, @user_id, @email, @created_at, @expires_at);

-- name: DeleteExpiredPasswordResetLinkBatch :execrows
-- The cleanup job deletes expired links, a batch at a time. Rows a request
-- or completion holds are left for a later batch instead of waited for.
DELETE FROM transient.password_reset_links WHERE token_hash IN (
    SELECT expired.token_hash FROM transient.password_reset_links expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: ReadPasswordChangedNotice :one
-- The notice reads the address when it runs, which can be long after the
-- reset.
SELECT email, (deactivated_at IS NULL)::boolean AS active FROM users WHERE id = @id;
