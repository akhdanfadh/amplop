-- make db-reset runs this file, and amplop migrate never does: it empties a
-- development database, whatever migrations made it.

-- +goose Up
-- A running amplop saves its schedules and queues only when it starts, so
-- after this it would go on without background work, and nothing would say
-- so. Every connection of a running copy is named "amplop" and its role,
-- unless the database's address or PGAPPNAME sets an application_name of its
-- own: such a copy is not seen here, so stop it first.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT FROM pg_stat_activity
               WHERE datname = current_database() AND application_name LIKE 'amplop %') THEN
        RAISE EXCEPTION 'amplop is running on this database: stop it, then run make db-reset again';
    END IF;
END $$;
-- +goose StatementEnd

DROP SCHEMA IF EXISTS transient CASCADE;
DROP SCHEMA public CASCADE;
CREATE SCHEMA public;
DROP SCHEMA IF EXISTS dbos CASCADE;
