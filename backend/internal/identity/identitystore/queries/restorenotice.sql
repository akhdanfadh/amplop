-- name: UpsertRestoreNotices :exec
-- One for every account, a deactivated one's too: it is shown once the
-- account is reactivated. A row still there from an earlier restore now
-- tells of this one, which nobody has dismissed yet.
INSERT INTO restore_notices (user_id) SELECT id FROM users
ON CONFLICT (user_id) DO UPDATE SET dismissed_at = NULL;

-- name: GetRestoreNotice :one
SELECT dismissed_at FROM restore_notices WHERE user_id = @user_id;

-- name: DismissRestoreNotice :exec
-- A repeat keeps the first time.
UPDATE restore_notices SET dismissed_at = @dismissed_at
WHERE user_id = @user_id AND dismissed_at IS NULL;
