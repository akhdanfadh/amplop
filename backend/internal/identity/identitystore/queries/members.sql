-- name: ReadMemberUsers :many
-- An unconfirmed enrollment is not a factor yet.
SELECT u.id, u.email, u.role, u.created_at, u.deactivated_at,
    (u.email_verified_at IS NOT NULL)::boolean AS email_verified,
    EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL) AS totp_enabled
FROM users u
ORDER BY u.created_at, u.id;

-- name: ReadMemberUser :one
-- One account as ReadMemberUsers lists it, without a lock. A statement that
-- waits for a lock reads user_totp as it was before the wait, so a status
-- change locks with LockUser first and runs this last.
SELECT u.id, u.email, u.role, u.created_at, u.deactivated_at,
    (u.email_verified_at IS NOT NULL)::boolean AS email_verified,
    EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL) AS totp_enabled
FROM users u
WHERE u.id = @user_id;
