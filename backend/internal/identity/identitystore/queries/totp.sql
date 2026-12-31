-- name: ReadUserTOTP :one
SELECT key_id, secret_ciphertext, confirmed_at, last_step, started_at, session_id
FROM user_totp WHERE user_id = @user_id;

-- name: ReadUserTOTPStatus :one
-- One statement keeps the factor, count, and offer consistent during
-- concurrent writes. It starts from the account, which has a row with or
-- without a factor.
SELECT (account.totp_offer_stopped_at IS NOT NULL)::boolean AS offer_stopped,
    factor.confirmed_at, factor.started_at, factor.session_id,
    (SELECT count(*) FROM totp_backup_codes AS codes WHERE codes.user_id = @user_id) AS backup_codes_left,
    waiting.expires_at AS waiting_expires_at
FROM users AS account
LEFT JOIN user_totp AS factor ON factor.user_id = account.id
LEFT JOIN transient.totp_waiting_backup_codes AS waiting ON waiting.user_id = factor.user_id
WHERE account.id = @user_id;

-- name: UpsertUserTOTP :exec
INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, last_step, started_at, session_id)
VALUES (@user_id, @key_id, @secret_ciphertext, @confirmed_at, @last_step, @started_at, @session_id)
ON CONFLICT (user_id) DO UPDATE SET
    key_id = EXCLUDED.key_id,
    secret_ciphertext = EXCLUDED.secret_ciphertext,
    confirmed_at = EXCLUDED.confirmed_at,
    last_step = EXCLUDED.last_step,
    started_at = EXCLUDED.started_at,
    session_id = EXCLUDED.session_id;

-- name: DeleteUserTOTP :exec
DELETE FROM user_totp WHERE user_id = @user_id;

-- name: ReadTOTPWaitingBackupCodes :one
SELECT code_hashes, key_id, codes_ciphertext, token_hash, expires_at
FROM transient.totp_waiting_backup_codes WHERE user_id = @user_id;

-- name: UpsertTOTPWaitingBackupCodes :exec
INSERT INTO transient.totp_waiting_backup_codes (user_id, code_hashes, key_id, codes_ciphertext, token_hash, expires_at)
VALUES (@user_id, @code_hashes, @key_id, @codes_ciphertext, @token_hash, @expires_at)
ON CONFLICT (user_id) DO UPDATE SET
    code_hashes = EXCLUDED.code_hashes,
    key_id = EXCLUDED.key_id,
    codes_ciphertext = EXCLUDED.codes_ciphertext,
    token_hash = EXCLUDED.token_hash,
    expires_at = EXCLUDED.expires_at;

-- name: DeleteTOTPWaitingBackupCodes :exec
DELETE FROM transient.totp_waiting_backup_codes WHERE user_id = @user_id;

-- name: DeleteExpiredTOTPWaitingBackupCodeBatch :execrows
-- The cleanup job deletes every member's backup codes that stopped
-- waiting, a batch at a time: an unfinished enrollment's set and an
-- unfinished replacement's. Go supplies the cutoff, so the expiry rule
-- stays in one place. Rows a request holds are left for a later batch
-- instead of waited for.
DELETE FROM transient.totp_waiting_backup_codes WHERE user_id IN (
    SELECT expired.user_id FROM transient.totp_waiting_backup_codes expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: InsertTOTPBackupCode :exec
INSERT INTO totp_backup_codes (user_id, code_hash)
VALUES (@user_id, @code_hash);

-- name: ReadTOTPBackupCodes :many
SELECT id, code_hash FROM totp_backup_codes
WHERE user_id = @user_id ORDER BY id;

-- name: ConsumeTOTPBackupCode :one
-- Consume only the matched member's row, in the protected action's transaction.
DELETE FROM totp_backup_codes
WHERE user_id = @user_id AND id = @id
RETURNING id;

-- name: DeleteTOTPBackupCodes :exec
DELETE FROM totp_backup_codes WHERE user_id = @user_id;

-- name: ListTOTPFactors :many
SELECT user_id, key_id, secret_ciphertext, confirmed_at, last_step, started_at, session_id
FROM user_totp ORDER BY user_id;

-- name: ListTOTPWaitingCopies :many
SELECT user_id, key_id::text AS key_id, codes_ciphertext
FROM transient.totp_waiting_backup_codes
WHERE key_id IS NOT NULL AND expires_at > @now
ORDER BY user_id;
