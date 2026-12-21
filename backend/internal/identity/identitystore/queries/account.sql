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

-- name: LockSignInUser :one
-- Compare password proof with the current hash while recovery shares this lock,
-- and see a deactivation that committed while the password was checked.
SELECT password_hash, role, (deactivated_at IS NOT NULL)::boolean AS deactivated
FROM users WHERE id = @user_id FOR UPDATE;

-- name: HasUserEmail :one
SELECT EXISTS (SELECT 1 FROM users WHERE email = @email);

-- name: UpdateUserEmailVerifiedAt :exec
UPDATE users SET email_verified_at = @email_verified_at WHERE id = @user_id;

-- name: UpdateUserDeactivatedAt :exec
UPDATE users SET deactivated_at = @deactivated_at WHERE id = @user_id;

-- name: UpdateUserPassword :exec
UPDATE users SET password_hash = @password_hash WHERE id = @user_id;
