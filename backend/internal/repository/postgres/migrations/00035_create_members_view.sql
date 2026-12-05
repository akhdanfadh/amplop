-- +goose Up
-- What mail's queries may know of a member: that the row exists, and
-- whether the member is active. Mail reads and locks a member through this
-- view and names users nowhere. A row lock taken through it locks the
-- member's row in users. PostgreSQL would let a query write through it;
-- the query files' check refuses one.
CREATE VIEW members AS
SELECT id, (deactivated_at IS NULL)::boolean AS active FROM users;

-- +goose Down
DROP VIEW members;
