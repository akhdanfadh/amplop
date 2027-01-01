-- name: UpsertRestoreNotices :exec
-- One for every account, a deactivated one's too: it is shown once the
-- account is reactivated. A row still there from an earlier restore now
-- tells of this one, which nobody was emailed about or dismissed yet.
INSERT INTO restore_notices (user_id) SELECT id FROM users
ON CONFLICT (user_id) DO UPDATE SET email = 'unsent', dismissed_at = NULL;

-- name: GetRestoreNotice :one
SELECT dismissed_at FROM restore_notices WHERE user_id = @user_id;

-- name: DismissRestoreNotice :exec
-- A repeat keeps the first time.
UPDATE restore_notices SET dismissed_at = @dismissed_at
WHERE user_id = @user_id AND dismissed_at IS NULL;

-- name: LockUnsentRestoreEmails :many
-- The active accounts with no email about the restore sent or on its way, and
-- the locks on their rows, so of two that save the emails the second waits and
-- finds them waiting. One who dismissed the banner too: a dismissal ends only
-- the banner.
SELECT users.id, users.role FROM restore_notices JOIN users ON users.id = user_id
WHERE restore_notices.email = 'unsent' AND deactivated_at IS NULL
ORDER BY users.id FOR UPDATE OF restore_notices;

-- name: ListRestoreEmails :many
-- The active accounts whose email about the restore is not sent.
SELECT users.email, users.role, restore_notices.email = 'waiting' AS waiting
FROM restore_notices JOIN users ON users.id = user_id
WHERE restore_notices.email <> 'sent' AND deactivated_at IS NULL
ORDER BY users.email;

-- name: GetWaitingRestoreEmail :one
-- No row: the account is deactivated or gone, or no email waits for it.
SELECT users.email, users.role, (users.password_expired_at IS NOT NULL)::boolean AS password_expired,
    (maintenance.reason IS NOT DISTINCT FROM 'restore')::boolean AS restore_maintenance
FROM restore_notices JOIN users ON users.id = user_id CROSS JOIN maintenance
WHERE user_id = @user_id AND restore_notices.email = 'waiting' AND deactivated_at IS NULL;

-- name: StartRestoreEmail :exec
UPDATE restore_notices SET email = 'waiting' WHERE user_id = @user_id;

-- name: EndRestoreEmail :exec
-- Only one that waits: a job that runs again after a crash finds a sent one,
-- which must stay sent. One that runs again after its unsent was saved, and
-- after an administrator sent the email anew, ends the new one as unsent: the
-- list then shows the account, and another press costs a second copy.
UPDATE restore_notices SET email = @email WHERE user_id = @user_id AND email = 'waiting';
