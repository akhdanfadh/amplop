-- name: InsertSyncState :exec
-- A new account's state: waiting for the full sync saved with it.
INSERT INTO sync_states (connected_account_id, status) VALUES (@connected_account_id, 'waiting');

-- name: LockSyncState :one
-- The position travels as text, empty for none.
SELECT connected_account_id, status, coalesce(position, '')::text AS position, sync_generation,
    failure, failed_at, last_synced_at
FROM sync_states
WHERE connected_account_id = @connected_account_id
-- No key column changes, so foreign key checks on the row need not wait.
FOR NO KEY UPDATE;

-- name: UpdateSyncState :exec
UPDATE sync_states SET
    status = @status,
    position = nullif(@position::text, ''),
    sync_generation = @sync_generation,
    failure = @failure,
    failed_at = @failed_at,
    last_synced_at = @last_synced_at
WHERE connected_account_id = @connected_account_id;

-- name: ReadSyncState :one
-- The same columns as LockSyncState, without the lock.
SELECT connected_account_id, status, coalesce(position, '')::text AS position, sync_generation,
    failure, failed_at, last_synced_at
FROM sync_states
WHERE connected_account_id = @connected_account_id;

-- name: ListDueSyncs :many
-- The accounts whose provider work may run, i.e. whose member is active and
-- which need no reconnect, and that are complete, waiting, running, or
-- failed at or before @failed_before.
SELECT s.connected_account_id, s.status, coalesce(s.position, '')::text AS position, s.failure
FROM sync_states s
JOIN connected_accounts ca ON ca.id = s.connected_account_id
JOIN members m ON m.id = ca.user_id
WHERE ca.needs_reconnect_since IS NULL
    AND m.active
    -- A running account's live run comes back from DBOS's deduplication;
    -- one whose run ended without recording how gets a new one.
    AND (s.status IN ('complete', 'waiting', 'running')
        OR (s.status = 'failed' AND s.failed_at <= @failed_before))
ORDER BY s.connected_account_id;

-- name: ConfirmSynced :exec
-- Records each account's check time as when its copy last matched the
-- provider, where it is still complete at the position checked with no
-- failure, and only forward, so a sync that finished since keeps its own.
UPDATE sync_states s
SET last_synced_at = c.checked_at
FROM (
    SELECT unnest(@connected_account_ids::bigint[]) AS connected_account_id,
        unnest(@positions::text[]) AS position,
        unnest(@checked_ats::timestamptz[]) AS checked_at
) c
WHERE s.connected_account_id = c.connected_account_id
    AND s.position = c.position
    AND s.status = 'complete'
    AND s.failure IS NULL
    -- Checked here, not with greatest(), so a time that would not move
    -- writes no new row version.
    AND (s.last_synced_at IS NULL OR s.last_synced_at < c.checked_at);

-- name: ReadRequestAccount :one
-- Whether a member's account needs reconnecting.
SELECT (needs_reconnect_since IS NOT NULL)::boolean AS needs_reconnect
FROM connected_accounts
WHERE id = @id AND user_id = @user_id;

-- name: LockSyncRequest :one
-- An account's last request time, locked for a request to sync it now.
SELECT sync_requested_at
FROM sync_states
WHERE connected_account_id = @connected_account_id
FOR NO KEY UPDATE;

-- name: UpdateSyncRequestedAt :exec
UPDATE sync_states SET sync_requested_at = @sync_requested_at
WHERE connected_account_id = @connected_account_id;

-- name: ListSyncReports :many
-- The accounts' sync states as the member sees them. A running full sync's
-- progress counts the messages stamped with its generation, through the
-- account's message index: an index on the generation would cost every
-- re-fetch its in-place (HOT) update.
SELECT s.connected_account_id, s.status, s.failure, s.failed_at, s.last_synced_at, s.sync_requested_at,
    CASE WHEN s.status = 'running' THEN (
        SELECT count(*) FROM messages m
        WHERE m.connected_account_id = s.connected_account_id AND m.sync_generation = s.sync_generation
    ) ELSE 0 END::bigint AS messages_so_far
FROM sync_states s
WHERE s.connected_account_id = ANY(@connected_account_ids::bigint[])
ORDER BY s.connected_account_id;

-- name: UpsertMailbox :batchexec
-- A mailbox the account already has keeps its row and ID, and so its
-- messages.
INSERT INTO mailboxes (connected_account_id, provider_mailbox_id, name, role, made_by, provider_parent_id)
VALUES (@connected_account_id, @provider_mailbox_id, @name, @role, @made_by, @provider_parent_id)
ON CONFLICT (connected_account_id, provider_mailbox_id) DO UPDATE SET
    name = excluded.name,
    role = excluded.role,
    made_by = excluded.made_by,
    provider_parent_id = excluded.provider_parent_id;

-- name: DeleteUnlistedMailboxes :exec
-- The account's mailboxes the provider no longer lists, with their
-- memberships.
DELETE FROM mailboxes
WHERE connected_account_id = @connected_account_id
    AND provider_mailbox_id <> ALL (@provider_mailbox_ids::text[]);

-- name: ListMailboxProviderIDs :many
SELECT provider_mailbox_id FROM mailboxes WHERE connected_account_id = @connected_account_id;

-- name: ListPlaceMailboxes :many
-- The member's accounts' mailboxes a conversation change can add to or
-- take out of: those of roles, and the member's own labels.
SELECT mb.connected_account_id, mb.id, mb.role, mb.provider_mailbox_id
FROM mailboxes mb
JOIN connected_accounts ca ON ca.id = mb.connected_account_id
WHERE ca.user_id = @user_id
    AND (mb.role = ANY (@roles::text[]) OR (mb.role IS NULL AND mb.made_by = 'member'))
ORDER BY mb.connected_account_id, mb.id;

-- name: ReadMemberAccountExists :one
SELECT EXISTS (
    SELECT 1 FROM connected_accounts WHERE id = @connected_account_id AND user_id = @user_id
);

-- name: ListAccountLabels :many
-- The account's own labels, those with no role that the member made, by
-- name, each with the label it nests under: one of the same account's own
-- labels, else none.
SELECT mb.id, mb.provider_mailbox_id, mb.name, parent.id AS parent_id
FROM mailboxes mb
LEFT JOIN mailboxes parent ON parent.connected_account_id = mb.connected_account_id
    AND parent.provider_mailbox_id = mb.provider_parent_id
    AND parent.role IS NULL AND parent.made_by = 'member'
WHERE mb.connected_account_id = @connected_account_id AND mb.role IS NULL AND mb.made_by = 'member'
ORDER BY mb.name, mb.id;

-- name: UpsertMessage :batchone
-- A message the account already has keeps its row and ID, so a repeated
-- sync step adds nothing.
INSERT INTO messages (connected_account_id, provider_message_id, provider_thread_id,
    internal_date, subject, from_addresses, reply_to_addresses, to_addresses,
    cc_addresses, preview, seen, flagged, internet_message_id, in_reply_to,
    internet_references, sync_generation, provider_version)
VALUES (@connected_account_id, @provider_message_id, @provider_thread_id,
    @internal_date, @subject, @from_addresses, @reply_to_addresses, @to_addresses,
    @cc_addresses, @preview, @seen, @flagged, @internet_message_id, @in_reply_to,
    @internet_references, @sync_generation, @provider_version)
ON CONFLICT (connected_account_id, provider_message_id) DO UPDATE SET
    provider_thread_id = excluded.provider_thread_id,
    internal_date = excluded.internal_date,
    subject = excluded.subject,
    from_addresses = excluded.from_addresses,
    reply_to_addresses = excluded.reply_to_addresses,
    to_addresses = excluded.to_addresses,
    cc_addresses = excluded.cc_addresses,
    preview = excluded.preview,
    seen = excluded.seen,
    flagged = excluded.flagged,
    internet_message_id = excluded.internet_message_id,
    in_reply_to = excluded.in_reply_to,
    internet_references = excluded.internet_references,
    sync_generation = excluded.sync_generation,
    provider_version = excluded.provider_version
RETURNING id;

-- name: DeleteMessageMailboxes :exec
DELETE FROM message_mailboxes WHERE message_id = ANY (@message_ids::uuid[]);

-- name: InsertMessageMailboxes :execrows
-- One membership per position of the two lists, which have the same
-- length; a pair whose mailbox the account does not have inserts nothing.
INSERT INTO message_mailboxes (connected_account_id, message_id, mailbox_id)
SELECT @connected_account_id, pair.message_id, mb.id
FROM (
    SELECT unnest(@message_ids::uuid[]) AS message_id,
        unnest(@provider_mailbox_ids::text[]) AS provider_mailbox_id
) AS pair
JOIN mailboxes mb ON mb.connected_account_id = @connected_account_id
    AND mb.provider_mailbox_id = pair.provider_mailbox_id;

-- name: DeleteMessages :one
-- Returns the deleted messages' IDs, each one's thread, whose conversation
-- changes, and the blob IDs their parts named. Every part of the statement
-- reads the rows as they were before it, so the select sees the parts the
-- delete cascades to.
WITH deleted AS (
    DELETE FROM messages m
    WHERE m.connected_account_id = @connected_account_id
        AND m.provider_message_id = ANY (@provider_message_ids::text[])
    RETURNING m.id, m.provider_thread_id
)
SELECT coalesce((SELECT array_agg(d.id) FROM deleted d), '{}')::uuid[] AS message_ids,
    coalesce((
        SELECT array_agg(d.provider_thread_id) FROM deleted d
    ), '{}')::text[] AS thread_ids,
    coalesce((
        SELECT array_agg(p.blob_id)
        FROM message_parts p
        JOIN deleted d ON d.id = p.message_id
        WHERE p.blob_id IS NOT NULL
    ), '{}')::uuid[] AS blob_ids;

-- name: DeleteEarlierMessages :one
-- Deletes up to @max_deleted of the messages no step of the account's
-- current generation saved. Returns their IDs, their threads, and the
-- blob IDs their parts named, as DeleteMessages does.
WITH deleted AS (
    DELETE FROM messages m
    WHERE m.id IN (
        SELECT earlier.id FROM messages earlier
        WHERE earlier.connected_account_id = @connected_account_id
            AND earlier.sync_generation < @sync_generation
        LIMIT @max_deleted
    )
    RETURNING m.id, m.provider_thread_id
)
SELECT coalesce((SELECT array_agg(d.id) FROM deleted d), '{}')::uuid[] AS message_ids,
    coalesce((
        SELECT array_agg(d.provider_thread_id) FROM deleted d
    ), '{}')::text[] AS thread_ids,
    coalesce((
        SELECT array_agg(p.blob_id)
        FROM message_parts p
        JOIN deleted d ON d.id = p.message_id
        WHERE p.blob_id IS NOT NULL
    ), '{}')::uuid[] AS blob_ids;

-- name: UpdateMessageFlags :many
-- Sets the flags and version of the account's messages named, one per
-- position of the four lists, which have the same length. A message the
-- account does not have is skipped, and so is one whose stored version is
-- newer. Returns the IDs and threads of those it set.
UPDATE messages m SET
    seen = u.seen,
    flagged = u.flagged,
    provider_version = u.provider_version
FROM (
    SELECT unnest(@provider_message_ids::text[]) AS provider_message_id,
        unnest(@seen::boolean[]) AS seen,
        unnest(@flagged::boolean[]) AS flagged,
        unnest(@provider_versions::bigint[]) AS provider_version
) AS u
WHERE m.connected_account_id = @connected_account_id
    AND m.provider_message_id = u.provider_message_id
    AND m.provider_version <= u.provider_version
RETURNING m.id, m.provider_message_id, m.provider_thread_id;

-- name: OldestMessage :one
-- When the provider received the account's oldest message, and whether it
-- has one; the time is the epoch when it has none.
SELECT (count(*) > 0)::boolean AS found,
    coalesce(min(internal_date), 'epoch')::timestamptz AS oldest
FROM messages
WHERE connected_account_id = @connected_account_id;

-- name: MarkMessageBodyFailed :execrows
UPDATE messages SET body_failed_at = @failed_at
WHERE connected_account_id = @connected_account_id AND id = @id;
