-- name: LockUsers :exec
-- Serialize setup claims and other user writes while allowing status reads.
LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE;

-- name: HasAdminUser :one
SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin');

-- name: InsertAdminUser :one
INSERT INTO users (email, password_hash, role, created_at)
VALUES (@email, @password_hash, 'admin', @created_at)
RETURNING id, email, role;

-- name: InsertMemberUser :one
INSERT INTO users (email, password_hash, role, email_verified_at, created_at)
VALUES (@email, @password_hash, 'member', @email_verified_at, @created_at)
RETURNING id, email, role;

-- name: ReadUserCredentials :one
SELECT id, email, role, password_hash FROM users
WHERE email = @email;

-- name: LockUser :one
-- Locks one member's row for a write that must see the account as it is
-- now and keep it so until commit, e.g. a role checked before a recovery.
SELECT id, email, role, deactivated_at FROM users WHERE id = @user_id FOR UPDATE;

-- name: ReadUserEmailVerified :one
-- Whether the account's address is verified. Run after LockUser, as its
-- own statement, so it reads the row as the lock holds it.
SELECT (email_verified_at IS NOT NULL)::boolean AS verified FROM users WHERE id = @user_id;

-- name: ReadUserPasswordHash :one
-- The account's password hash, and when it expired, NULL while it has not.
-- Run after LockUser, as its own statement, so it reads the row as the lock
-- holds it.
SELECT password_hash, password_expired_at FROM users WHERE id = @user_id;

-- name: HasUserEmail :one
SELECT EXISTS (SELECT 1 FROM users WHERE email = @email);

-- name: UpdateUserEmailVerifiedAt :exec
UPDATE users SET email_verified_at = @email_verified_at WHERE id = @user_id;

-- name: UpdateUserDeactivatedAt :exec
UPDATE users SET deactivated_at = @deactivated_at WHERE id = @user_id;

-- name: UpdateUserPassword :exec
-- A new password has not expired.
UPDATE users SET password_hash = @password_hash, password_expired_at = NULL WHERE id = @user_id;

-- name: ExpireMemberUserPasswords :exec
-- Every member's, deactivated ones included: they may be reactivated later.
UPDATE users SET password_expired_at = @expired_at WHERE role = 'member';

-- name: ReadUserPasswordStakes :one
-- Whose passwords an end of maintenance decides on, and whether the restore
-- stopped an administrator's, which the end only reports.
SELECT
    EXISTS (SELECT FROM users WHERE role = 'member') AS has_members,
    EXISTS (SELECT FROM users WHERE role = 'member' AND deactivated_at IS NULL) AS has_active_members,
    EXISTS (SELECT FROM users WHERE role = 'admin' AND password_expired_at IS NOT NULL) AS admin_expired;

-- name: ExpireAdminUserPasswordsWithoutTOTP :exec
-- An administrator can sign in during maintenance, and without a confirmed
-- factor the restored password would be enough.
UPDATE users SET password_expired_at = @expired_at
WHERE role = 'admin' AND NOT EXISTS (
    SELECT FROM user_totp WHERE user_totp.user_id = users.id AND user_totp.confirmed_at IS NOT NULL);

-- name: ReadUserID :one
-- The ID of the account with the email, if any. A password reset request and
-- a wrong password run it for every address, so an answer takes the same work
-- either way.
SELECT id FROM users WHERE email = @email;

-- name: UpdateUserTOTPOfferStoppedAt :exec
-- Saves when the account stopped the offer, or NULL, which starts it anew.
UPDATE users SET totp_offer_stopped_at = @stopped_at WHERE id = @user_id;

-- name: ReadUserTOTPOfferStoppedAt :one
-- Run after LockUser, as its own statement, so it reads the row as the lock
-- holds it.
SELECT totp_offer_stopped_at FROM users WHERE id = @user_id;
