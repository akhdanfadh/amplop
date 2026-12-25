-- name: InsertSession :exec
INSERT INTO sessions (token_hash, user_id, created_at, last_used_at, expires_at, user_agent, signed_in_from)
VALUES (@token_hash, @user_id, @created_at, @last_used_at, @expires_at, @user_agent, @signed_in_from);

-- name: TouchSession :exec
UPDATE sessions SET last_used_at = @last_used_at WHERE token_hash = @token_hash;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = @token_hash;

-- name: ReadUserSession :one
SELECT id FROM sessions WHERE user_id = @user_id AND token_hash = @token_hash;

-- name: LockUserSession :one
-- An enrollment's finish locks the session it replaces, under the member's
-- lock, until it has replaced it.
SELECT id FROM sessions WHERE user_id = @user_id AND token_hash = @token_hash FOR UPDATE;

-- name: DeleteUserSessionByID :one
-- The owner is part of the lookup, so another user's id finds nothing.
-- Returns the deleted row so Go can tell a live session from an expired one.
DELETE FROM sessions WHERE user_id = @user_id AND id = @id
RETURNING token_hash, user_id, created_at, last_used_at, expires_at, user_agent, signed_in_from, id;

-- name: ReadUserSessions :many
-- Expiry is a Go rule, so expired rows are returned too. Random ids only
-- keep rows with equal sign-in times in one order.
SELECT token_hash, user_id, created_at, last_used_at, expires_at, user_agent, signed_in_from, id
FROM sessions WHERE user_id = @user_id
ORDER BY created_at DESC, id DESC;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = @user_id;

-- name: DeleteUserSurplusSessions :one
-- Keeps the member's @keep most recently used live sessions, and returns
-- how many live ones it deleted. It counts them as they were when it chose
-- them: an expired one that a request uses while this waits for its row is
-- deleted as expired, so it is not counted as live. Go supplies the number
-- and both limits, so the rules stay in one place. The expired ones go in
-- the same statement: a statement of their own would hold their connect
-- states while this one waits for a session, which goes back up the lock
-- order.
WITH deleted AS (
    DELETE FROM sessions WHERE sessions.user_id = @user_id AND sessions.token_hash NOT IN (
        SELECT kept.token_hash FROM sessions kept
        WHERE kept.user_id = @user_id AND kept.expires_at > @expires_by AND kept.last_used_at > @last_used_by
        ORDER BY kept.last_used_at DESC, kept.created_at DESC, kept.id DESC
        LIMIT @keep)
    RETURNING sessions.token_hash)
SELECT count(*) FROM deleted JOIN sessions chosen ON chosen.token_hash = deleted.token_hash
WHERE chosen.expires_at > @expires_by AND chosen.last_used_at > @last_used_by;

-- name: DeleteExpiredSessionBatch :execrows
-- The cleanup job deletes every member's expired sessions, a batch at a
-- time. Go supplies both limits, so the expiry rule stays in one place.
-- Sessions a request holds are left for a later batch instead of waited
-- for; a deleted session's connect states go with it and are waited for.
DELETE FROM sessions WHERE token_hash IN (
    SELECT expired.token_hash FROM sessions expired
    WHERE expired.expires_at <= @expires_by OR expired.last_used_at <= @last_used_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: DeleteUserOtherSessions :many
-- Returns the deleted rows so Go can count the ones that were still live.
DELETE FROM sessions WHERE user_id = @user_id AND token_hash <> @keep
RETURNING token_hash, user_id, created_at, last_used_at, expires_at, user_agent, signed_in_from, id;

-- name: ReadSessionIdentity :one
-- The session with its account, the factor used for access, and whether
-- the account's email is verified, read as one snapshot. An expired row is
-- returned too: the rules in Go decide what a row's times mean. A
-- deactivated account's session identifies no one.
SELECT sessions.token_hash, sessions.user_id, sessions.created_at, sessions.last_used_at,
    sessions.expires_at, sessions.user_agent, sessions.signed_in_from, sessions.id,
    users.email, users.role,
    (user_totp.confirmed_at IS NOT NULL)::boolean AS totp_confirmed,
    (users.email_verified_at IS NOT NULL)::boolean AS email_verified
FROM sessions
JOIN users ON users.id = sessions.user_id
LEFT JOIN user_totp ON user_totp.user_id = users.id
WHERE sessions.token_hash = @token_hash AND users.deactivated_at IS NULL;

-- name: LockAttemptClient :exec
-- LockAttemptClient takes a transaction-scoped advisory lock for one client.
-- It also covers the first attempt, when there is no row to lock yet.
SELECT pg_advisory_xact_lock(hashtextextended('amplop.sign-in:' || @client_prefix::text, 0));

-- name: InsertSignInAttempt :one
INSERT INTO sign_in_attempts (email, client_prefix, created_at)
VALUES (@email, @client_prefix, @created_at)
RETURNING id;

-- name: ListSignInAttempts :many
-- The client's attempts within the window; the cleanup deletes older ones.
SELECT email, client_prefix, created_at FROM sign_in_attempts
WHERE client_prefix = @client_prefix AND created_at > @since;

-- name: DeleteOldSignInAttemptBatch :execrows
-- The cleanup job deletes attempts no limit counts, a batch at a time.
-- Rows another transaction holds are left for a later batch instead of
-- waited for.
DELETE FROM sign_in_attempts WHERE id IN (
    SELECT old.id FROM sign_in_attempts old
    WHERE old.created_at <= @since
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: DeleteSignInAttempt :exec
DELETE FROM sign_in_attempts WHERE id = @id;

-- name: DeleteSignInAttemptsByEmail :exec
DELETE FROM sign_in_attempts WHERE email = @email;

-- name: InsertSignInChallenge :exec
INSERT INTO sign_in_challenges (token_hash, user_id, expires_at)
VALUES (@token_hash, @user_id, @expires_at);

-- name: ReadSignInChallengeUser :one
-- Locate the owner before locking the user, then recheck the owned challenge.
SELECT user_id FROM sign_in_challenges WHERE token_hash = @token_hash;

-- name: ReadUserSignInChallenge :one
-- Read under the member's lock, which every request that writes a
-- challenge takes first. The cleanup takes none, and deletes only ones
-- that no request uses any more.
SELECT expires_at, failures FROM sign_in_challenges
WHERE user_id = @user_id AND token_hash = @token_hash;

-- name: UpdateSignInChallengeFailures :exec
UPDATE sign_in_challenges SET failures = @failures
WHERE user_id = @user_id AND token_hash = @token_hash;

-- name: DeleteSignInChallenge :one
-- Consume with the protected action; rollback leaves the challenge available.
DELETE FROM sign_in_challenges
WHERE user_id = @user_id AND token_hash = @token_hash
RETURNING token_hash;

-- name: DeleteUserExpiredSignInChallenges :exec
-- The password step prunes its own member's expired challenges, so the
-- table stays small however often someone signs in.
DELETE FROM sign_in_challenges
WHERE user_id = @user_id AND expires_at <= @cutoff;

-- name: DeleteExpiredSignInChallengeBatch :execrows
-- The cleanup job deletes every member's expired challenges, a batch at a
-- time. Rows a sign-in holds are left for a later batch instead of waited
-- for.
DELETE FROM sign_in_challenges WHERE token_hash IN (
    SELECT expired.token_hash FROM sign_in_challenges expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: DeleteUserSignInChallenges :execrows
DELETE FROM sign_in_challenges WHERE user_id = @user_id;
