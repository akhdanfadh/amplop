-- name: ListEmailVerificationLinkTimes :many
SELECT created_at FROM email_verification_links WHERE user_id = @user_id;

-- name: InsertEmailVerificationLink :exec
INSERT INTO email_verification_links (token_hash, user_id, email, created_at, expires_at)
VALUES (@token_hash, @user_id, @email, @created_at, @expires_at);

-- name: ReadEmailVerificationLink :one
SELECT user_id, email, created_at, expires_at FROM email_verification_links
WHERE token_hash = @token_hash;

-- name: DeleteUserEmailVerificationLinks :exec
DELETE FROM email_verification_links WHERE user_id = @user_id;

-- name: DeleteExpiredEmailVerificationLinkBatch :execrows
-- The cleanup job deletes every user's expired links, a batch at a time.
-- Rows a user's redeem or deactivation holds are left for a later batch
-- instead of waited for, so the two cannot deadlock.
DELETE FROM email_verification_links WHERE token_hash IN (
    SELECT expired.token_hash FROM email_verification_links expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);
