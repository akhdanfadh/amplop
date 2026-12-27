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
		"transient.sessions": identityQueries + "sessions.sql",
		"system_email":       identityQueries + "systememail.sql",
		"members":            identityQueries,
		"connected_accounts": mailQueries + "connectedaccount.sql",
		"outgoing_messages":  mailQueries + "outgoingmessage.sql",
		"audit_events":       kitQueries + "auditevents.sql",
	},
	settingsTables: []string{"system_email"},
	contentTables:  []string{"outgoing_messages"},
}

// schema is a small set of migrations: a table for each kind of rule, the
// members view, and two tables of one name a later Up part drops.
var schema = files(map[string]string{
	"00001_create_tables.sql": `-- +goose Up
CREATE SCHEMA transient;
CREATE TABLE users (id bigint PRIMARY KEY, deactivated_at timestamptz);
CREATE TABLE transient.sessions (id bigint PRIMARY KEY, user_id bigint NOT NULL REFERENCES users);
CREATE TABLE system_email (id boolean PRIMARY KEY, host text NOT NULL);
CREATE TABLE connected_accounts (id bigint PRIMARY KEY, user_id bigint NOT NULL REFERENCES users);
CREATE TABLE outgoing_messages (id bigint PRIMARY KEY, connected_account_id bigint NOT NULL REFERENCES connected_accounts, body text NOT NULL);
CREATE TABLE audit_events (id bigint PRIMARY KEY, action text NOT NULL);
CREATE TABLE dropped_later (id bigint PRIMARY KEY);
CREATE TABLE transient.dropped_later (id bigint PRIMARY KEY);

-- +goose Down
DROP TABLE transient.dropped_later;
DROP TABLE dropped_later;
DROP TABLE audit_events;
DROP TABLE outgoing_messages;
DROP TABLE connected_accounts;
DROP TABLE system_email;
DROP TABLE transient.sessions;
DROP TABLE users;
DROP SCHEMA transient;
`,
	"00002_create_members_view.sql": `-- +goose Up
CREATE VIEW members AS
SELECT id, (deactivated_at IS NULL)::boolean AS active FROM users;
DROP TABLE dropped_later, transient.dropped_later;

-- +goose Down
CREATE TABLE transient.dropped_later (id bigint PRIMARY KEY);
CREATE TABLE dropped_later (id bigint PRIMARY KEY);
DROP VIEW members;
`,
})

// allowed are query files that keep the rules, among them a lock through
// a view and a lock on another feature's table, which name a relation and
// write nothing.
var allowed = files(map[string]string{
	identityQueries + "sessions.sql": `-- name: DeleteUserSessions :exec
DELETE FROM transient.sessions WHERE user_id = @user_id;
`,
	identityQueries + "users.sql": `-- name: LockUserSessions :exec
LOCK TABLE transient.sessions IN SHARE ROW EXCLUSIVE MODE;

-- name: LockSessions :many
SELECT id FROM transient.sessions WHERE user_id = @user_id FOR UPDATE;

-- name: UpdateUser :exec
UPDATE users SET deactivated_at = NULL WHERE id = @id;
`,
	mailQueries + "connectedaccount.sql": `-- name: LockAccountMember :one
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

// mailFile returns a file system holding text as mail's connectedaccount.sql.
func mailFile(text string) fstest.MapFS {
	return files(map[string]string{mailQueries + "connectedaccount.sql": text})
}

// noOwner is the end of the message for a relation with no owner.
const noOwner = "has no owner: add it to owners in querylint's rules.go, with the one query file that writes it. If it holds a message's text or bytes, add it to contentTables too."

// place is what the message for a migration's relation adds to [noOwner].
const place = " If its rows end by themselves, it may belong in the schema transient: the comment above CREATE SCHEMA transient says when."

// otherArea is the end of the message for a relation of the other area.
const otherArea = "a query names only its own area's tables and the views another area offers, e.g. members; reach %s through an interface its feature declares, or a view of it."

// noCollation is the end of the message for SQL that uses lower by the
// database's locale.
const noCollation = `uses lower without a collation, so it follows the database's locale: in one it turns É into é, in another I into ı. Name one, e.g. lower(email COLLATE "C"), which changes only A to Z, as emailaddress.Parse does.`

// Each kind of break fails, naming the file, the query and the relation,
// and saying what to do instead; the queries that keep the rules pass.
func TestLint(t *testing.T) {
	cases := []struct {
		name                string
		migrations, queries fstest.MapFS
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
			want: []string{migrations + ": drafts " + noOwner + place},
		},
		{
			name: "a table made with the schema public", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_create_drafts.sql": "-- +goose Up\nCREATE TABLE public.drafts (id bigint PRIMARY KEY, body text NOT NULL);\n",
			})),
			want: []string{migrations + "/00003_create_drafts.sql: public.drafts: write it without its schema, as drafts."},
		},
		{
			name: "an index on a table named with the schema public", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_index_users.sql": "-- +goose Up\nCREATE INDEX users_deactivated_at_idx ON public.users (deactivated_at);\n",
			})),
			want: []string{migrations + "/00003_index_users.sql: public.users: write it without its schema, as users."},
		},
		{
			name: "a drop of a table named with the schema public", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_drop_system_email.sql": "-- +goose Up\nDROP TABLE public.system_email;\n",
			})),
			want: []string{migrations + "/00003_drop_system_email.sql: public.system_email: write it without its schema, as system_email."},
		},
		{
			name: "a drop of an index named with the schema public", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_drop_index.sql": "-- +goose Up\nDROP INDEX public.users_deactivated_at_idx;\n",
			})),
			want: []string{migrations + "/00003_drop_index.sql: public.users_deactivated_at_idx: write it without its schema, as users_deactivated_at_idx."},
		},
		{
			name: "names under the schema public in other statements", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_comment_on_tables.sql": `-- +goose Up
-- public.in_a_line_comment names nothing.
COMMENT ON TABLE public.users IS 'public.in_a_string names nothing.';
COMMENT ON COLUMN public.users.id IS NULL;
COMMENT ON TABLE "public".system_email IS NULL;
ALTER SEQUENCE account_numbers OWNED BY PUBLIC /* public.in_a_block_comment */ -- and a line comment
. connected_accounts.id;
GRANT SELECT ON users TO PUBLIC;
COMMENT ON TABLE "PUBLIC".in_another_schema IS NULL;
`,
			})),
			want: []string{
				migrations + "/00003_comment_on_tables.sql: public.connected_accounts: write it without its schema, as connected_accounts.",
				migrations + "/00003_comment_on_tables.sql: public.system_email: write it without its schema, as system_email.",
				migrations + "/00003_comment_on_tables.sql: public.users: write it without its schema, as users.",
			},
		},
		{
			name: "renamed relations and a materialized view", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_rename_relations.sql": `-- +goose Up
ALTER TABLE system_email RENAME TO system_mail;
CREATE MATERIALIZED VIEW account_counts AS SELECT user_id, count(*) AS accounts FROM connected_accounts GROUP BY user_id;
ALTER MATERIALIZED VIEW account_counts RENAME TO account_totals;
ALTER VIEW members RENAME TO people;
ALTER TABLE transient.sessions RENAME TO visits;
CREATE VIEW transient.visitors AS SELECT user_id FROM transient.visits;
CREATE MATERIALIZED VIEW transient.visit_counts AS SELECT user_id, count(*) AS visits FROM transient.visits GROUP BY user_id;
CREATE VIEW transient.dropped_view AS SELECT id FROM transient.visits;
DROP VIEW transient.dropped_view;
CREATE MATERIALIZED VIEW transient.dropped_counts AS SELECT count(*) AS visits FROM transient.visits;
DROP MATERIALIZED VIEW transient.dropped_counts;
CREATE STATISTICS connected_accounts ON id, user_id FROM connected_accounts;
DROP STATISTICS connected_accounts;
`,
			})),
			want: []string{
				migrations + ": account_totals " + noOwner + place,
				migrations + ": people " + noOwner + place,
				migrations + ": system_mail " + noOwner + place,
				migrations + ": transient.visit_counts " + noOwner + place,
				migrations + ": transient.visitors " + noOwner + place,
				migrations + ": transient.visits " + noOwner + place,
				"querylint's rules.go: members is in owners, but no migration leaves it: remove it, or give it the name the migrations left.",
				"querylint's rules.go: system_email is in owners, but no migration leaves it: remove it, or give it the name the migrations left.",
				"querylint's rules.go: transient.sessions is in owners, but no migration leaves it: remove it, or give it the name the migrations left.",
			},
		},
		{
			name: "a second writer", migrations: schema,
			queries: files(map[string]string{
				identityQueries + "sessions.sql": "-- name: DeactivateSessionUser :exec\nUPDATE users SET deactivated_at = now() WHERE id = @id;\n",
				identityQueries + "users.sql": `-- name: ClearSessions :exec
TRUNCATE transient.sessions;

-- name: MergeSessions :exec
MERGE INTO transient.sessions s USING users u ON s.user_id = u.id WHEN MATCHED THEN DELETE;

-- name: InsertSession :exec
INSERT INTO transient.sessions (id, user_id) VALUES (@id, @user_id);

-- name: MoveSession :exec
UPDATE transient.sessions SET user_id = @user_id WHERE id = @id;

-- name: DeleteSession :exec
DELETE FROM transient.sessions WHERE id = @id;
`,
			}),
			want: []string{
				identityQueries + "sessions.sql: DeactivateSessionUser writes users, which " + identityQueries + "users.sql owns: move the write to users.sql and call it through the database package.",
				identityQueries + "users.sql: ClearSessions writes transient.sessions, which " + identityQueries + "sessions.sql owns: move the write to sessions.sql and call it through the database package.",
				identityQueries + "users.sql: MergeSessions writes transient.sessions, which " + identityQueries + "sessions.sql owns: move the write to sessions.sql and call it through the database package.",
				identityQueries + "users.sql: InsertSession writes transient.sessions, which " + identityQueries + "sessions.sql owns: move the write to sessions.sql and call it through the database package.",
				identityQueries + "users.sql: MoveSession writes transient.sessions, which " + identityQueries + "sessions.sql owns: move the write to sessions.sql and call it through the database package.",
				identityQueries + "users.sql: DeleteSession writes transient.sessions, which " + identityQueries + "sessions.sql owns: move the write to sessions.sql and call it through the database package.",
			},
		},
		{
			name: "a settings table read elsewhere", migrations: schema,
			queries: files(map[string]string{
				identityQueries + "users.sql": "-- name: ReadUserMailHost :one\nSELECT host FROM system_email;\n",
			}),
			want: []string{
				identityQueries + "users.sql: ReadUserMailHost names system_email, a settings table only " + identityQueries + "systememail.sql names: move the query there and call it through the database package.",
			},
		},
		{
			name: "a content table read elsewhere", migrations: schema,
			queries: mailFile("-- name: CountAccountBodies :one\nSELECT count(*) FROM outgoing_messages om\nJOIN connected_accounts ca ON ca.id = om.connected_account_id;\n"),
			want: []string{
				mailQueries + "connectedaccount.sql: CountAccountBodies names outgoing_messages, which holds message content only " + mailQueries + "outgoingmessage.sql names: move the query there and call it through the database package.",
			},
		},
		{
			name: "a mail query that names users", migrations: schema,
			queries: mailFile("-- name: ReadAccountMember :one\nSELECT u.deactivated_at\nFROM connected_accounts ca\nJOIN users u ON u.id = ca.user_id\nWHERE ca.id = @id;\n"),
			want: []string{
				mailQueries + "connectedaccount.sql: ReadAccountMember names users, which belongs to identity: " + fmt.Sprintf(otherArea, "identity"),
			},
		},
		{
			name: "a table hidden behind a common table expression", migrations: schema,
			queries: mailFile("-- name: ReadUserIDs :many\nWITH users AS (SELECT 1 AS id) SELECT id FROM public.users;\n"),
			want: []string{
				mailQueries + "connectedaccount.sql: ReadUserIDs names public.users: write it without its schema, as users.",
			},
		},
		{
			name: "a transient table named with another schema", migrations: schema,
			queries: files(map[string]string{
				identityQueries + "sessions.sql": "-- name: DeleteSession :exec\nDELETE FROM public.sessions WHERE id = @id;\n",
			}),
			want: []string{
				identityQueries + "sessions.sql: DeleteSession names public.sessions: write it with the schema its migration gives it, as transient.sessions.",
			},
		},
		{
			name: "a write to a transient table with no owner", queries: files(map[string]string{
				identityQueries + "sessions.sql": "-- name: InsertVisit :exec\nINSERT INTO transient.visits (id) VALUES (@id);\n",
			}),
			migrations: with(schema, files(map[string]string{
				"00003_create_visits.sql": "-- +goose Up\nCREATE TABLE transient.visits (id bigint PRIMARY KEY);\n",
			})),
			want: []string{
				migrations + ": transient.visits " + noOwner + place,
				identityQueries + "sessions.sql: InsertVisit names transient.visits: add it to owners in querylint's rules.go if a migration makes it.",
			},
		},
		{
			name: "an identity query that names a mail table", migrations: schema,
			queries: files(map[string]string{
				identityQueries + "users.sql": "-- name: CountUserAccounts :one\nWITH accounts AS (\n    SELECT id FROM connected_accounts WHERE user_id = @user_id\n)\nSELECT count(*) FROM accounts;\n",
			}),
			want: []string{
				identityQueries + "users.sql: CountUserAccounts names connected_accounts, which belongs to mail: " + fmt.Sprintf(otherArea, "mail"),
			},
		},
		{
			name: "a write to members", migrations: schema,
			queries: mailFile("-- name: DeleteMember :exec\nDELETE FROM members WHERE id = @id;\n"),
			want: []string{
				mailQueries + "connectedaccount.sql: DeleteMember writes members, a view nothing writes: write the table under it through the query file that owns that table.",
			},
		},
		{
			name: "an area that writes the audit table", migrations: schema,
			queries: mailFile("-- name: InsertAccountAudit :exec\nINSERT INTO audit_events (id, action) VALUES (@id, 'connected');\n"),
			want: []string{
				mailQueries + "connectedaccount.sql: InsertAccountAudit writes audit_events, which the database kit owns: use its functions instead, postgres.InsertAuditEvent or the package attemptstore.",
			},
		},
		{
			name: "an area that reads the audit table", migrations: schema,
			queries: mailFile("-- name: CountAudits :one\nSELECT count(*) FROM audit_events;\n"),
			want: []string{
				mailQueries + "connectedaccount.sql: CountAudits names audit_events, which the database kit owns: add the query to " + kitQueries + "auditevents.sql and call it through the kit.",
			},
		},
		{
			name: "the kit naming an area's table", migrations: schema,
			queries: files(map[string]string{
				kitQueries + "auditevents.sql": "-- name: InsertUserAudit :exec\nINSERT INTO audit_events (id, action) SELECT id, 'seen' FROM users;\n",
			}),
			want: []string{
				kitQueries + "auditevents.sql: InsertUserAudit names users, which belongs to identity: " + fmt.Sprintf(otherArea, "identity"),
			},
		},
		{
			name: "a write to a table with no owner", migrations: schema,
			queries: mailFile("-- name: InsertDraft :exec\nINSERT INTO drafts (id, body) VALUES (@id, @body);\n"),
			want: []string{
				mailQueries + "connectedaccount.sql: InsertDraft writes drafts, which " + noOwner,
			},
		},
		{
			name: "a migration that changes case by the database's locale", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_index_host.sql": "-- +goose Up\nCREATE UNIQUE INDEX system_email_host_idx ON system_email (lower(host));\n",
			})),
			want: []string{migrations + "/00003_index_host.sql: " + noCollation},
		},
		{
			name: "a migration PostgreSQL cannot parse", queries: allowed,
			migrations: with(schema, files(map[string]string{
				"00003_create_drafts.sql": "-- +goose Up\nCREATE TABEL drafts (id bigint PRIMARY KEY);\n",
			})),
			want: []string{migrations + `/00003_create_drafts.sql: parse: syntax error at or near "TABEL"`},
		},
		{
			name: "a folder with no migration", queries: allowed,
			want: []string{migrations + ": no migrations"},
		},
		{
			name: "a migration that cannot be read", queries: allowed,
			migrations: with(schema, files(map[string]string{"00003_create_drafts.sql/a_folder": ""})),
			want:       []string{"read 00003_create_drafts.sql: invalid argument"},
		},
		{
			name: "a query that changes case by the database's locale", migrations: schema,
			queries: files(map[string]string{
				identityQueries + "systememail.sql": "-- name: ReadMailHost :one\nSELECT lower(host) FROM system_email;\n",
			}),
			want: []string{identityQueries + "systememail.sql: ReadMailHost " + noCollation},
		},
		{
			name: "a query PostgreSQL cannot parse", migrations: schema,
			queries: mailFile("-- name: CountAccounts :one\nSELECT count(*) FORM connected_accounts;\n"),
			want: []string{
				mailQueries + `connectedaccount.sql: CountAccounts: parse: syntax error at or near "connected_accounts"`,
			},
		},
		{
			name: "a query named in a block comment", migrations: schema,
			queries: mailFile(`/* name: ReadUserIDs :many */
SELECT id FROM users;

-- name: CountAccounts :one
SELECT count(*) FROM connected_accounts;

/* name: ReadUserEmails :many */
SELECT id FROM users;
`),
			want: []string{
				mailQueries + `connectedaccount.sql: SQL before the first query's "-- name:" line: start each query with a "-- name:" line, the form querylint reads.`,
				mailQueries + `connectedaccount.sql: CountAccounts holds 2 statements: give each query its own "-- name:" line, the form querylint reads.`,
			},
		},
		{
			name: "a name line with no name", migrations: schema,
			queries: mailFile("-- name: CountAccounts :one\nSELECT count(*) FROM connected_accounts;\n\n-- name: \n"),
			want: []string{
				mailQueries + `connectedaccount.sql: a "-- name:" line names no query: give it the query's name.`,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			problems := lint(c.migrations, c.queries, testRules)

			assert.Equal(t, c.want, problems)
		})
	}
}
