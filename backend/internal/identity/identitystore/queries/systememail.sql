-- name: LockSystemEmail :exec
-- Serialize settings writes, including the first, while allowing reads.
LOCK TABLE system_email IN SHARE ROW EXCLUSIVE MODE;

-- name: DeleteSystemEmail :one
-- Removes the settings, under LockSystemEmail, and returns what a recovery
-- prints of them, never the password.
DELETE FROM system_email RETURNING host, port, security, username, from_address, from_name;

-- name: ReadSystemEmail :one
SELECT host, port, security, username, password_key_id, password_ciphertext,
    from_address, from_name, tested_at, revision
FROM system_email;

-- name: UpsertSystemEmail :exec
INSERT INTO system_email (host, port, security, username, password_key_id,
    password_ciphertext, from_address, from_name)
VALUES (@host, @port, @security, @username, @password_key_id,
    @password_ciphertext, @from_address, @from_name)
ON CONFLICT (id) DO UPDATE SET
    host = EXCLUDED.host,
    port = EXCLUDED.port,
    security = EXCLUDED.security,
    username = EXCLUDED.username,
    password_key_id = EXCLUDED.password_key_id,
    password_ciphertext = EXCLUDED.password_ciphertext,
    from_address = EXCLUDED.from_address,
    from_name = EXCLUDED.from_name,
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
