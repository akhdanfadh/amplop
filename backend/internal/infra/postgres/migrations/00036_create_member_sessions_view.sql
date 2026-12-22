-- +goose Up
-- What mail's queries may know of a session: that it exists. A row lock
-- taken through it locks the session's row in sessions.
CREATE VIEW member_sessions AS
SELECT id FROM sessions;

-- +goose Down
DROP VIEW member_sessions;
