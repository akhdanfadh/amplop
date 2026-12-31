-- name: ReadMaintenance :one
SELECT active FROM maintenance;

-- name: LockMaintenance :one
SELECT active FROM maintenance FOR UPDATE;

-- name: SaveMaintenance :exec
UPDATE maintenance SET active = @active;
