-- name: NextConnectedAccountID :one
-- The id a new account's sealed token is bound to before its row exists.
SELECT nextval(pg_get_serial_sequence('connected_accounts', 'id'));

-- name: LockAccountColors :exec
-- Holds the user's account colours until the transaction ends, so two
-- connects of one user take colours one after the other.
SELECT pg_advisory_xact_lock(hashtextextended('amplop.account-color:' || (@user_id::bigint)::text, 0));

-- name: InsertConnectedAccount :one
-- Inserts nothing, and returns no row, when the user already has the
-- provider's subject. The account takes the lowest of the eight colours
-- the user's other accounts use least.
INSERT INTO connected_accounts (id, user_id, provider, email, oauth_subject,
    refresh_token_key_id, refresh_token_ciphertext, created_at, color)
OVERRIDING SYSTEM VALUE
VALUES (@id, @user_id, @provider, @email, @oauth_subject,
    @refresh_token_key_id, @refresh_token_ciphertext, @created_at, (
        SELECT slot::smallint FROM generate_series(1, 8) AS slot
        ORDER BY (SELECT count(*) FROM connected_accounts other
            WHERE other.user_id = @user_id AND other.color = slot), slot
        LIMIT 1
    ))
ON CONFLICT (user_id, provider, oauth_subject) DO NOTHING
RETURNING id, user_id, provider, email, oauth_subject, needs_reconnect_since, created_at, name, color;

-- name: LockConnectedAccount :one
SELECT id, user_id, provider, email, oauth_subject, needs_reconnect_since, created_at, name, color
FROM connected_accounts
WHERE id = @id AND user_id = @user_id
-- No key column changes, so foreign key checks on the row need not wait.
FOR NO KEY UPDATE;

-- name: UpdateConnectedAccount :one
-- A new token clears needs_reconnect_since: Google has just accepted it.
UPDATE connected_accounts SET
    email = @email,
    refresh_token_key_id = @refresh_token_key_id,
    refresh_token_ciphertext = @refresh_token_ciphertext,
    needs_reconnect_since = NULL
WHERE id = @id AND user_id = @user_id
RETURNING id, user_id, provider, email, oauth_subject, needs_reconnect_since, created_at, name, color;

-- name: ListConnectedAccounts :many
-- With the credential, so the service can tell whether a key still opens it.
SELECT id, user_id, provider, email, oauth_subject, needs_reconnect_since, created_at, name, color,
    refresh_token_key_id, refresh_token_ciphertext
FROM connected_accounts
WHERE user_id = @user_id
ORDER BY created_at, id;

-- name: RenameConnectedAccount :one
-- An empty name clears it. Returns the credential too, so the service can
-- tell whether a key still opens it.
UPDATE connected_accounts SET name = nullif(@name::text, '')
WHERE id = @id AND user_id = @user_id
RETURNING id, user_id, provider, email, oauth_subject, needs_reconnect_since, created_at, name, color,
    refresh_token_key_id, refresh_token_ciphertext;

-- name: DeleteConnectedAccount :one
-- Returns the credential too, so the service can tell whether the disconnect
-- keeps it for revocation.
DELETE FROM connected_accounts WHERE id = @id AND user_id = @user_id
RETURNING id, user_id, provider, email, oauth_subject, needs_reconnect_since, created_at, name, color,
    refresh_token_key_id, refresh_token_ciphertext;

-- name: InsertAccountRemoval :one
INSERT INTO account_removals (user_id, account_id, provider, oauth_subject,
    refresh_token_key_id, refresh_token_ciphertext)
VALUES (@user_id, @account_id, @provider, @oauth_subject,
    @refresh_token_key_id, @refresh_token_ciphertext)
RETURNING id;

-- name: ReadAccountRemoval :one
-- shared is whether a connected account is the same provider's account,
-- whose grant revoking would end too.
SELECT r.user_id, r.account_id, r.refresh_token_key_id, r.refresh_token_ciphertext,
    EXISTS (
        SELECT 1 FROM connected_accounts ca
        WHERE ca.provider = r.provider AND ca.oauth_subject = r.oauth_subject
    ) AS shared
FROM account_removals r
WHERE r.id = @id;

-- name: DeleteAccountRemoval :exec
DELETE FROM account_removals WHERE id = @id;

-- name: ReadConnectedAccountAccess :one
SELECT ca.user_id, ca.refresh_token_key_id, ca.refresh_token_ciphertext,
    (ca.needs_reconnect_since IS NOT NULL)::boolean AS needs_reconnect,
    (NOT m.active)::boolean AS deactivated
FROM connected_accounts ca
JOIN members m ON m.id = ca.user_id
WHERE ca.id = @id;

-- name: ReplaceConnectedAccountToken :execrows
-- Replaces only the token the caller read, so a reconnect or another job's
-- replacement saved meanwhile stays. Google accepted that token to send the
-- replacement, so a refusal another job recorded against it is cleared.
UPDATE connected_accounts SET
    refresh_token_key_id = @refresh_token_key_id,
    refresh_token_ciphertext = @refresh_token_ciphertext,
    needs_reconnect_since = NULL
WHERE id = @id AND refresh_token_ciphertext = @current_ciphertext;

-- name: MarkConnectedAccountReconnect :execrows
-- Marks only the token the caller had refused, and keeps the first time.
UPDATE connected_accounts SET
    needs_reconnect_since = coalesce(needs_reconnect_since, sqlc.arg(at)::timestamptz)
WHERE id = @id AND refresh_token_ciphertext = @current_ciphertext;

-- name: LockConnectStateSession :one
-- The key share lock keeps the session from being deleted until the
-- transaction ends, so a sign-out waits and then deletes the state saved
-- meanwhile with it. Without the lock the state's foreign key would refuse
-- a session ended meanwhile with SQLSTATE 23503, an error no caller can
-- name, where this read finds no session.
SELECT id FROM transient.member_sessions WHERE id = @id FOR KEY SHARE;

-- name: LockConnectStateAccount :one
-- The key share lock keeps the account from being deleted until the
-- transaction ends, so a disconnect waits and then deletes the state saved
-- meanwhile with it. Without the lock the state's foreign key would refuse
-- an account deleted meanwhile with SQLSTATE 23503, an error no caller can
-- name, where this read finds no account.
SELECT id FROM connected_accounts WHERE id = @id AND user_id = @user_id FOR KEY SHARE;

-- name: InsertConnectState :exec
INSERT INTO transient.connect_states (state_hash, user_id, session_id, account_id,
    code_verifier, created_at, expires_at)
VALUES (@state_hash, @user_id, @session_id, @account_id,
    @code_verifier, @created_at, @expires_at);

-- name: DeleteConnectState :one
-- Taking the row deletes it, so a state works once whatever happens next.
DELETE FROM transient.connect_states WHERE state_hash = @state_hash
RETURNING user_id, session_id, account_id, code_verifier, created_at, expires_at;

-- name: LockMember :one
-- Serializes a member's connect starts, so the throttle counts every state,
-- and a member's sends (outgoingmessage.sql), so the send limit counts every
-- attempt and a repeated Idempotency-Key finds the message the first request
-- saved; and reads whether a deactivation committed first. No key column
-- changes, so rows referencing the member need not wait.
SELECT (NOT active)::boolean AS deactivated
FROM members WHERE id = @user_id FOR NO KEY UPDATE;

-- name: ListConnectStateTimes :many
SELECT created_at FROM transient.connect_states WHERE user_id = @user_id;

-- name: DeleteExpiredConnectStateBatch :execrows
-- The cleanup job deletes every member's expired states, a batch at a time.
-- Rows a cascade is deleting, e.g. a disconnect's with the account or a
-- sign-out's with the session, are left for a later batch instead of
-- waited for: that delete may wait for a row the batch holds.
DELETE FROM transient.connect_states WHERE state_hash IN (
    SELECT expired.state_hash FROM transient.connect_states expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: UpdateConnectedAccountEmail :exec
-- Gmail's address for the account, which a send found changed.
UPDATE connected_accounts SET email = @email WHERE id = @id;

-- name: ListAccountTokens :many
SELECT user_id, id AS account_id, refresh_token_key_id, refresh_token_ciphertext
FROM connected_accounts WHERE needs_reconnect_since IS NULL ORDER BY id;

-- name: ListAccountRemovalTokens :many
SELECT user_id, account_id, refresh_token_key_id, refresh_token_ciphertext
FROM account_removals ORDER BY id;
