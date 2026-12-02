-- name: InsertAuditEvent :exec
-- A NULL actor is the host operator, or someone without a session, e.g. the
-- holder of an email verification link; a NULL target is no account.
INSERT INTO audit_events (occurred_at, action, actor_user_id, target_user_id)
VALUES (@occurred_at, @action, @actor_user_id, @target_user_id);
