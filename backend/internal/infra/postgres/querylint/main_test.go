package main

import (
	"fmt"
	"maps"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
)

// testRules are the rules for [schema].
var testRules = rules{
	owners: map[string]string{
		"users":              identityQueries + "users.sql",
		"sessions":           identityQueries + "sessions.sql",
		"system_email":       identityQueries + "systememail.sql",
		"members":            identityQueries,
		"connected_accounts": mailQueries + "connectedaccounts.sql",
		"outgoing_messages":  mailQueries + "outgoingmessages.sql",
		"audit_events":       kitQueries + "auditevents.sql",
	},
	settingsTables: []string{"system_email"},
	contentTables:  []string{"outgoing_messages"},
	exceptions:     []exception{{identityQueries + "sessions.sql", "DeactivateSessionUser", "writes users"}},
}

// schema is a small set of migrations: a table for each kind of rule, the
// members view, and a table a later Up part drops.
var schema = files(map[string]string{
	"00001_create_tables.sql": `-- +goose Up
CREATE TABLE users (id bigint PRIMARY KEY, deactivated_at timestamptz);
CREATE TABLE sessions (id bigint PRIMARY KEY, user_id bigint NOT NULL REFERENCES users);
CREATE TABLE system_email (id boolean PRIMARY KEY, host text NOT NULL);
CREATE TABLE connected_accounts (id bigint PRIMARY KEY, user_id bigint NOT NULL REFERENCES users);
CREATE TABLE outgoing_messages (id bigint PRIMARY KEY, connected_account_id bigint NOT NULL REFERENCES connected_accounts, body text NOT NULL);
CREATE TABLE audit_events (id bigint PRIMARY KEY, action text NOT NULL);
CREATE TABLE dropped_later (id bigint PRIMARY KEY);

-- +goose Down
DROP TABLE dropped_later;
DROP TABLE audit_events;
DROP TABLE outgoing_messages;
DROP TABLE connected_accounts;
DROP TABLE system_email;
DROP TABLE sessions;
DROP TABLE users;
`,
	"00002_create_members_view.sql": `-- +goose Up
CREATE VIEW members AS
SELECT id, (deactivated_at IS NULL)::boolean AS active FROM users;
DROP TABLE dropped_later;

-- +goose Down
CREATE TABLE dropped_later (id bigint PRIMARY KEY);
DROP VIEW members;
`,
})

// allowed are query files that keep the rules, among them a lock through
// a view and a lock on another feature's table, which name a relation and
// write nothing, and a write to another file's table that testRules allows.
var allowed = files(map[string]string{
	identityQueries + "sessions.sql": `-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = @user_id;

-- name: DeactivateSessionUser :exec
UPDATE users SET deactivated_at = now() WHERE id = @id;
`,
	identityQueries + "users.sql": `-- name: LockUserSessions :exec
LOCK TABLE sessions IN SHARE ROW EXCLUSIVE MODE;

-- name: LockSessions :many
SELECT id FROM sessions WHERE user_id = @user_id FOR UPDATE;

-- name: UpdateUser :exec
UPDATE users SET deactivated_at = NULL WHERE id = @id;
`,
	mailQueries + "connectedaccounts.sql": `-- name: LockAccountMember :one
SELECT (NOT m.active)::boolean AS deactivated
FROM connected_accounts ca
JOIN members m ON m.id = ca.user_id
WHERE ca.id = @id
FOR SHARE OF m;

-- name: CountAccounts :one
SELECT count(*) FROM connected_accounts;
`,
	kitQueries + "auditevents.sql": `-- name: InsertAuditEvent :exec
INSERT INTO audit_events (id, action) VALUES (@id, @action);
`,
})

// files returns a file system holding each named file's text.
func files(texts map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, text := range texts {
		fsys[name] = &fstest.MapFile{Data: []byte(text)}
	}
	return fsys
}

// with returns a copy of fsys with the files of more added.
func with(fsys, more fstest.MapFS) fstest.MapFS {
	all := maps.Clone(fsys)
	maps.Copy(all, more)
	return all
}

// mailFile returns a file system holding text as mail's connectedaccounts.sql.
func mailFile(text string) fstest.MapFS {
	return files(map[string]string{mailQueries + "connectedaccounts.sql": text})
}

// noOwner is the end of the message for a relation with no owner.
const noOwner = "has no owner: add it to owners in querylint's rules.go, with the one query file that writes it. If it holds a message's text or bytes, add it to contentTables too."

// otherArea is the end of the message for a relation of the other area.
const otherArea = "a query names only its own area's tables and the views another area offers, e.g. members; reach %s through an interface its feature declares, or a view of it."

// Each kind of break fails, naming the file, the query and the relation,
// and saying what to do instead; the queries that keep the rules pass.
func TestLint(t *testing.T) {
	cases := []struct {
		name                string
		migrations, queries fstest.MapFS
		exceptions          []exception
		want                []string
	}{
		{
			name: "allowed", migrations: schema, queries: allowed,
		},
		{
			name: "a table with no owner", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_create_drafts.sql": "-- +goose Up\nCREATE TABLE drafts (id bigint PRIMARY KEY, body text NOT NULL);\n",
			})),
			want: []string{migrations + ": drafts " + noOwner},
		},
		{
			name: "renamed relations and a materialized view", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_rename_relations.sql": `-- +goose Up
ALTER TABLE system_email RENAME TO system_mail;
CREATE MATERIALIZED VIEW account_counts AS SELECT user_id, count(*) AS accounts FROM connected_accounts GROUP BY user_id;
ALTER MATERIALIZED VIEW account_counts RENAME TO account_totals;
ALTER VIEW members RENAME TO people;
-- A trigger named like a table drops no table.
DROP TRIGGER IF EXISTS users ON sessions;
`,
			})),
			want: []string{
				migrations + ": account_totals " + noOwner,
				migrations + ": people " + noOwner,
				migrations + ": system_mail " + noOwner,
				"querylint's rules.go: members is in owners, but no migration leaves it: remove it, or give it the name the migrations left.",
				"querylint's rules.go: system_email is in owners, but no migration leaves it: remove it, or give it the name the migrations left.",
			},
		},
		{
			name: "a second writer", migrations: schema, exceptions: []exception{},
			queries: files(map[string]string{
				identityQueries + "sessions.sql": "-- name: DeactivateSessionUser :exec\nUPDATE users SET deactivated_at = now() WHERE id = @id;\n",
				identityQueries + "users.sql": `-- name: ClearSessions :exec
TRUNCATE sessions;

-- name: MergeSessions :exec
MERGE INTO sessions s USING users u ON s.user_id = u.id WHEN MATCHED THEN DELETE;
`,
			}),
			want: []string{
				identityQueries + "sessions.sql: DeactivateSessionUser writes users, which " + identityQueries + "users.sql owns: move the write to users.sql and call it through the database package.",
				identityQueries + "users.sql: ClearSessions writes sessions, which " + identityQueries + "sessions.sql owns: move the write to sessions.sql and call it through the database package.",
				identityQueries + "users.sql: MergeSessions writes sessions, which " + identityQueries + "sessions.sql owns: move the write to sessions.sql and call it through the database package.",
			},
		},
		{
			name: "a settings table read elsewhere", migrations: schema, exceptions: []exception{},
			queries: files(map[string]string{
				identityQueries + "users.sql": "-- name: ReadUserMailHost :one\nSELECT host FROM system_email;\n",
			}),
			want: []string{
				identityQueries + "users.sql: ReadUserMailHost names system_email, a settings table only " + identityQueries + "systememail.sql names: move the query there and call it through the database package.",
			},
		},
		{
			name: "a content table read elsewhere", migrations: schema, exceptions: []exception{},
			queries: mailFile("-- name: CountAccountBodies :one\nSELECT count(*) FROM outgoing_messages om\nJOIN connected_accounts ca ON ca.id = om.connected_account_id;\n"),
			want: []string{
				mailQueries + "connectedaccounts.sql: CountAccountBodies names outgoing_messages, which holds message content only " + mailQueries + "outgoingmessages.sql names: move the query there and call it through the database package.",
			},
		},
		{
			name: "a mail query that names users", migrations: schema, exceptions: []exception{},
			queries: mailFile("-- name: ReadAccountMember :one\nSELECT u.deactivated_at\nFROM connected_accounts ca\nJOIN users u ON u.id = ca.user_id\nWHERE ca.id = @id;\n"),
			want: []string{
				mailQueries + "connectedaccounts.sql: ReadAccountMember names users, which belongs to identity: " + fmt.Sprintf(otherArea, "identity"),
			},
		},
		{
			name: "a table hidden behind a common table expression", migrations: schema, exceptions: []exception{},
			queries: mailFile("-- name: ReadUserIDs :many\nWITH users AS (SELECT 1 AS id) SELECT id FROM public.users;\n"),
			want: []string{
				mailQueries + "connectedaccounts.sql: ReadUserIDs names users, which belongs to identity: " + fmt.Sprintf(otherArea, "identity"),
			},
		},
		{
			name: "an identity query that names a mail table", migrations: schema, exceptions: []exception{},
			queries: files(map[string]string{
				identityQueries + "users.sql": "-- name: CountUserAccounts :one\nWITH accounts AS (\n    SELECT id FROM connected_accounts WHERE user_id = @user_id\n)\nSELECT count(*) FROM accounts;\n",
			}),
			want: []string{
				identityQueries + "users.sql: CountUserAccounts names connected_accounts, which belongs to mail: " + fmt.Sprintf(otherArea, "mail"),
			},
		},
		{
			name: "a write to members", migrations: schema, exceptions: []exception{},
			queries: mailFile("-- name: DeleteMember :exec\nDELETE FROM members WHERE id = @id;\n"),
			want: []string{
				mailQueries + "connectedaccounts.sql: DeleteMember writes members, a view nothing writes: write the table under it through the query file that owns that table.",
			},
		},
		{
			name: "an area that writes the audit table", migrations: schema, exceptions: []exception{},
			queries: mailFile("-- name: InsertAccountAudit :exec\nINSERT INTO audit_events (id, action) VALUES (@id, 'connected');\n"),
			want: []string{
				mailQueries + "connectedaccounts.sql: InsertAccountAudit writes audit_events, which the database kit owns: record an audit event with the kit's InsertAuditEvent instead.",
			},
		},
		{
			name: "an area that reads the audit table", migrations: schema, exceptions: []exception{},
			queries: mailFile("-- name: CountAudits :one\nSELECT count(*) FROM audit_events;\n"),
			want: []string{
				mailQueries + "connectedaccounts.sql: CountAudits names audit_events, which the database kit owns: add the query to " + kitQueries + "auditevents.sql and call it through the kit.",
			},
		},
		{
			name: "the kit naming an area's table", migrations: schema, exceptions: []exception{},
			queries: files(map[string]string{
				kitQueries + "auditevents.sql": "-- name: InsertUserAudit :exec\nINSERT INTO audit_events (id, action) SELECT id, 'seen' FROM users;\n",
			}),
			want: []string{
				kitQueries + "auditevents.sql: InsertUserAudit names users, which belongs to identity: " + fmt.Sprintf(otherArea, "identity"),
			},
		},
		{
			name: "a write to a table with no owner", migrations: schema, exceptions: []exception{},
			queries: mailFile("-- name: InsertDraft :exec\nINSERT INTO drafts (id, body) VALUES (@id, @body);\n"),
			want: []string{
				mailQueries + "connectedaccounts.sql: InsertDraft writes drafts, which " + noOwner,
			},
		},
		{
			name: "a query named in a block comment", migrations: schema, exceptions: []exception{},
			queries: mailFile(`/* name: ReadUserIDs :many */
SELECT id FROM users;

-- name: CountAccounts :one
SELECT count(*) FROM connected_accounts;

/* name: ReadUserEmails :many */
SELECT id FROM users;
`),
			want: []string{
				mailQueries + `connectedaccounts.sql: SQL before the first query's "-- name:" line: start each query with a "-- name:" line, the form querylint reads.`,
				mailQueries + `connectedaccounts.sql: CountAccounts holds 2 statements: give each query its own "-- name:" line, the form querylint reads.`,
			},
		},
		{
			name: "a name line with no name", migrations: schema, exceptions: []exception{},
			queries: mailFile("-- name: CountAccounts :one\nSELECT count(*) FROM connected_accounts;\n\n-- name: \n"),
			want: []string{
				mailQueries + `connectedaccounts.sql: a "-- name:" line names no query: give it the query's name.`,
			},
		},
		{
			name: "an exception no query needs", migrations: schema, queries: allowed,
			exceptions: append([]exception{{identityQueries + "users.sql", "LockSessions", "writes sessions"}}, testRules.exceptions...),
			want: []string{
				`querylint's rules.go: the exception "writes sessions" of LockSessions in ` + identityQueries + `users.sql is no longer needed: remove it from exceptions.`,
			},
		},
		{
			name: "an exception's query name in another file", migrations: schema,
			queries: mailFile("-- name: DeactivateSessionUser :exec\nUPDATE users SET deactivated_at = now() WHERE id = @id;\n"),
			want: []string{
				mailQueries + "connectedaccounts.sql: DeactivateSessionUser writes users, which belongs to identity: " + fmt.Sprintf(otherArea, "identity"),
				`querylint's rules.go: the exception "writes users" of DeactivateSessionUser in ` + identityQueries + `sessions.sql is no longer needed: remove it from exceptions.`,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			given := testRules
			if c.exceptions != nil {
				given.exceptions = c.exceptions
			}

			problems := lint(c.migrations, c.queries, given)

			assert.Equal(t, c.want, problems)
		})
	}
}
