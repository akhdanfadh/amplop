-- name: LockSystemEmail :exec
-- Serialize settings writes, including the first, while allowing reads.
LOCK TABLE system_email IN SHARE ROW EXCLUSIVE MODE;

-- name: DeleteSystemEmail :one
-- Removes the settings, under LockSystemEmail, and returns what a recovery
-- prints of them, never the password.
DELETE FROM system_email RETURNING host, port, security, username, from_address, from_name;

-- name: ReadSystemEmail :one
SELECT s.host, s.port, s.security, s.username, s.password_key_id,
    s.password_ciphertext, s.from_address, s.from_name, s.tested_at, s.revision,
    s.saved_at, u.email AS saved_by_email
FROM system_email s
JOIN users u ON u.id = s.saved_by_user_id;

-- name: UpsertSystemEmail :exec
INSERT INTO system_email (host, port, security, username, password_key_id,
    password_ciphertext, from_address, from_name, saved_at, saved_by_user_id)
VALUES (@host, @port, @security, @username, @password_key_id,
    @password_ciphertext, @from_address, @from_name, @saved_at, @saved_by_user_id)
ON CONFLICT (id) DO UPDATE SET
    host = EXCLUDED.host,
    port = EXCLUDED.port,
    security = EXCLUDED.security,
    username = EXCLUDED.username,
    password_key_id = EXCLUDED.password_key_id,
    password_ciphertext = EXCLUDED.password_ciphertext,
    from_address = EXCLUDED.from_address,
    from_name = EXCLUDED.from_name,
    saved_at = EXCLUDED.saved_at,
    saved_by_user_id = EXCLUDED.saved_by_user_id,
    -- New settings have not passed a test, and a test of the old revision
    -- must not be recorded for them.
    tested_at = NULL,
    revision = system_email.revision + 1;

-- name: UpdateSystemEmailTestedAt :exec
UPDATE system_email SET tested_at = @tested_at
    -- A save since the read changed the revision, so this matches no row. Only
    -- a removal starts the revision at 1 again; a test message ends with its
    -- request, long before the settings can be entered anew.
    WHERE revision = @revision;

-- name: InsertSystemEmailReplacement :one
-- Copies the settings in force, for a save that is about to replace them.
INSERT INTO system_email_replacements (host, port, security, username,
    password_key_id, password_ciphertext, from_address, from_name)
SELECT host, port, security, username, password_key_id, password_ciphertext,
    from_address, from_name
FROM system_email
RETURNING id;

-- name: ReadSystemEmailChangeNotice :one
-- One change notice: the replaced settings, the email of the actor, the
-- administrator who saved the new ones, and the recipient's, NULL when they
-- are missing or deactivated. The actor exists: the save's audit event names
-- them.
SELECT r.host, r.port, r.security, r.username, r.password_key_id,
    r.password_ciphertext, r.from_address, r.from_name,
    actor.email AS actor_email, recipient.email AS recipient_email
FROM system_email_replacements r
JOIN users actor ON actor.id = @actor_id
LEFT JOIN users recipient ON recipient.id = @recipient_id AND recipient.deactivated_at IS NULL
WHERE r.id = @id;

-- name: ListSystemEmailReplacementPasswords :many
SELECT host, port, security, username, password_key_id, password_ciphertext
FROM system_email_replacements WHERE password_key_id IS NOT NULL ORDER BY id;

-- name: DeleteSystemEmailReplacement :exec
DELETE FROM system_email_replacements WHERE id = @id;
