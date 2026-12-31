-- name: ReadMaintenance :one
SELECT active, reason FROM maintenance;

-- name: ReadMaintenanceRow :one
-- The whole row, for what an end depends on. ReadMaintenance stays small,
-- since every tab that waits out maintenance asks it.
SELECT active, reason, keep_passwords FROM maintenance;

-- name: LockMaintenance :one
SELECT active, reason, keep_passwords FROM maintenance FOR UPDATE;

-- name: SaveMaintenance :exec
UPDATE maintenance SET active = @active, reason = sqlc.narg('reason'), keep_passwords = @keep_passwords;
