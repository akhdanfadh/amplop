-- name: InsertSession :exec
INSERT INTO transient.sessions (token_hash, user_id, created_at, last_used_at, expires_at, user_agent, signed_in_from)
VALUES (@token_hash, @user_id, @created_at, @last_used_at, @expires_at, @user_agent, @signed_in_from);

-- name: TouchSession :exec
UPDATE transient.sessions SET last_used_at = @last_used_at WHERE token_hash = @token_hash;

-- name: DeleteSession :exec
DELETE FROM transient.sessions WHERE token_hash = @token_hash;

-- name: ReadUserSession :one
SELECT id FROM transient.sessions WHERE user_id = @user_id AND token_hash = @token_hash;

-- name: ReadUserSessionByID :one
-- Whether the member's session is still saved. Run after the lock taken by
-- the ending this read must see, e.g. LockUser for a password reset, or
-- LockSystemEmail for a recovery that removes the settings, as its own
-- statement: one that waits for the lock reads other tables as they were
-- before the wait. Another ending, e.g. a sign-out, can still follow this
-- read.
SELECT id FROM transient.sessions WHERE user_id = @user_id AND id = @id;

-- name: LockUserSession :one
-- An enrollment's finish locks the session it replaces, under the member's
-- lock, until it has replaced it.
SELECT id FROM transient.sessions WHERE user_id = @user_id AND token_hash = @token_hash FOR UPDATE;

-- name: DeleteUserSessionByID :one
-- The owner is part of the lookup, so another user's id finds nothing.
-- Returns the deleted row so Go can tell a live session from an expired one.
DELETE FROM transient.sessions WHERE user_id = @user_id AND id = @id
RETURNING token_hash, user_id, created_at, last_used_at, expires_at, user_agent, signed_in_from, id;

-- name: ReadUserSessions :many
-- Expiry is a Go rule, so expired rows are returned too. Random ids only
-- keep rows with equal sign-in times in one order.
SELECT token_hash, user_id, created_at, last_used_at, expires_at, user_agent, signed_in_from, id
FROM transient.sessions WHERE user_id = @user_id
ORDER BY created_at DESC, id DESC;

-- name: DeleteUserSessions :exec
DELETE FROM transient.sessions WHERE user_id = @user_id;

-- name: DeleteUserSurplusSessions :one
-- Keeps the member's @keep most recently used live sessions, and returns
-- how many live ones it deleted. It counts them as they were when it chose
-- them: an expired one that a request uses while this waits for its row is
-- deleted as expired, so it is not counted as live. Go supplies the number
-- and both limits, so the rules stay in one place. The expired ones go in
-- the same statement: a statement of their own would hold their connect
-- states while this one waits for a session, which goes back up the lock
-- order.
--
-- The session with the hash @replaced, the one the sign-in's request
-- carried, goes in the same statement for the same reason, whoever owns it.
-- It is neither kept, so a member's own makes the room first, nor counted. A
-- hash no session has, e.g. the zero hash, deletes nothing more.
WITH deleted AS (
    DELETE FROM transient.sessions WHERE sessions.token_hash = @replaced
        OR (sessions.user_id = @user_id AND sessions.token_hash NOT IN (
            SELECT kept.token_hash FROM transient.sessions kept
            WHERE kept.user_id = @user_id AND kept.token_hash <> @replaced
                AND kept.expires_at > @expires_by AND kept.last_used_at > @last_used_by
            ORDER BY kept.last_used_at DESC, kept.created_at DESC, kept.id DESC
            LIMIT @keep))
    RETURNING sessions.token_hash)
SELECT count(*) FROM deleted JOIN transient.sessions chosen ON chosen.token_hash = deleted.token_hash
WHERE chosen.token_hash <> @replaced AND chosen.expires_at > @expires_by AND chosen.last_used_at > @last_used_by;

-- name: DeleteExpiredSessionBatch :execrows
-- The cleanup job deletes every member's expired sessions, a batch at a
-- time. Go supplies both limits, so the expiry rule stays in one place.
-- Sessions a request holds are left for a later batch instead of waited
-- for; a deleted session's connect states go with it and are waited for.
DELETE FROM transient.sessions WHERE token_hash IN (
    SELECT expired.token_hash FROM transient.sessions expired
    WHERE expired.expires_at <= @expires_by OR expired.last_used_at <= @last_used_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: DeleteUserOtherSessions :many
-- Returns the deleted rows so Go can count the ones that were still live.
DELETE FROM transient.sessions WHERE user_id = @user_id AND token_hash <> @keep
RETURNING token_hash, user_id, created_at, last_used_at, expires_at, user_agent, signed_in_from, id;

-- name: ReadSessionIdentity :one
-- The session with its account, whether the account's email is verified, and
-- whether and why amplop is under maintenance, read as one snapshot. An expired
-- row is returned too: the rules in Go decide what a row's times mean, and what
-- the account may do with it under maintenance. A session identifies no one
-- when its account is deactivated or its password has expired: a copy that had
-- not stopped at a restore may have saved one.
SELECT sessions.token_hash, sessions.user_id, sessions.created_at, sessions.last_used_at,
    sessions.expires_at, sessions.user_agent, sessions.signed_in_from, sessions.id,
    users.email, users.role,
    (users.email_verified_at IS NOT NULL)::boolean AS email_verified,
    maintenance.active AS under_maintenance,
    maintenance.reason AS maintenance_reason
FROM transient.sessions
JOIN users ON users.id = sessions.user_id
CROSS JOIN maintenance
WHERE sessions.token_hash = @token_hash AND users.deactivated_at IS NULL AND users.password_expired_at IS NULL;

-- name: InsertSignInChallenge :exec
INSERT INTO transient.sign_in_challenges (token_hash, user_id, expires_at)
VALUES (@token_hash, @user_id, @expires_at);

-- name: ReadSignInChallengeUser :one
-- Locate the owner before locking the user, then recheck the owned challenge.
SELECT user_id FROM transient.sign_in_challenges WHERE token_hash = @token_hash;

-- name: ReadUserSignInChallenge :one
-- Read under the member's lock, which every request that writes a
-- challenge takes first. The cleanup takes none, and deletes only ones
-- that no request uses any more.
SELECT expires_at, failures FROM transient.sign_in_challenges
WHERE user_id = @user_id AND token_hash = @token_hash;

-- name: UpdateSignInChallengeFailures :exec
UPDATE transient.sign_in_challenges SET failures = @failures
WHERE user_id = @user_id AND token_hash = @token_hash;

-- name: DeleteSignInChallenge :one
-- Consume with the protected action; rollback leaves the challenge available.
DELETE FROM transient.sign_in_challenges
WHERE user_id = @user_id AND token_hash = @token_hash
RETURNING token_hash;

-- name: DeleteUserExpiredSignInChallenges :exec
-- The password step prunes its own member's expired challenges, so the
-- table stays small however often someone signs in.
DELETE FROM transient.sign_in_challenges
WHERE user_id = @user_id AND expires_at <= @cutoff;

-- name: DeleteExpiredSignInChallengeBatch :execrows
-- The cleanup job deletes every member's expired challenges, a batch at a
-- time. Rows a sign-in holds are left for a later batch instead of waited
-- for.
DELETE FROM transient.sign_in_challenges WHERE token_hash IN (
    SELECT expired.token_hash FROM transient.sign_in_challenges expired
    WHERE expired.expires_at <= @expired_by
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED);

-- name: DeleteUserSignInChallenges :execrows
DELETE FROM transient.sign_in_challenges WHERE user_id = @user_id;

-- name: ReadMaintenanceAndUserExpiry :one
-- What decides the reason a refused sign-in gives. It names no account, so it
-- answers the same for every email.
SELECT active, EXISTS (
    SELECT FROM users WHERE deactivated_at IS NULL AND password_expired_at > @since) AS recently_expired
FROM maintenance;
