-- name: ReadMaintenance :one
SELECT active, reason FROM maintenance;

-- name: LockMaintenance :one
SELECT active, reason FROM maintenance FOR UPDATE;

-- name: SaveMaintenance :exec
UPDATE maintenance SET active = @active, reason = sqlc.narg('reason');
