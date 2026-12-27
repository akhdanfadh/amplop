package main

import (
	"testing"

	pg_query "github.com/pganalyze/pg_query_go/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each function and operator that changes or ignores case is found unless
// an operand names a collation other than the database's own.
func TestCaseWithoutCollation(t *testing.T) {
	for _, c := range []struct{ name, sql, want string }{
		{"lower", `SELECT lower(email) FROM users`, "lower"},
		{"upper", `SELECT upper(email) FROM users`, "upper"},
		{"initcap", `SELECT initcap(email) FROM users`, "initcap"},
		{"casefold", `SELECT casefold(email) FROM users`, "casefold"},
		{"ILIKE", `SELECT 1 FROM users WHERE email ILIKE 'a%'`, "ILIKE"},
		{"NOT ILIKE", `SELECT 1 FROM users WHERE email NOT ILIKE 'a%'`, "NOT ILIKE"},
		{"~*", `SELECT 1 FROM users WHERE email ~* 'a'`, "~*"},
		{"!~*", `SELECT 1 FROM users WHERE email !~* 'a'`, "!~*"},
		{"a function named with its schema", `SELECT pg_catalog.lower(email) FROM users`, "lower"},
		{"an operator before a list", `SELECT 1 FROM users WHERE email ILIKE ANY (ARRAY['a%'])`, "ILIKE"},
		{"an operator before a subquery", `SELECT 1 FROM users WHERE email ILIKE ANY (SELECT name FROM mailboxes)`, "ILIKE"},
		{"a table's check", `CREATE TABLE t (email text CHECK (email = lower(email)))`, "lower"},
		{"an index", `CREATE UNIQUE INDEX i ON t (upper(email))`, "upper"},
		{"the database's own collation", `SELECT lower(email COLLATE "default") FROM users`, "lower"},
		{"one use of two names a collation", `SELECT lower(email COLLATE "C"), upper(email) FROM users`, "upper"},

		{"a function with a collation is allowed", `SELECT lower(email COLLATE "C") FROM users`, ""},
		{"an operator with a collation is allowed", `SELECT 1 FROM users WHERE email COLLATE "C" ILIKE 'a%'`, ""},
		{"an operator with a collation on its right is allowed", `SELECT 1 FROM users WHERE email ILIKE 'a%' COLLATE "C"`, ""},
		{"a subquery's operator with a collation is allowed", `SELECT 1 FROM users WHERE email COLLATE "C" ILIKE ANY (SELECT name FROM mailboxes)`, ""},
		{"LIKE and another function are allowed", `SELECT count(*) FROM users WHERE email LIKE 'a%'`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given
			tree, err := pg_query.Parse(c.sql)
			require.NoError(t, err)

			// When
			use := caseWithoutCollation(tree)

			// Then
			assert.Equal(t, c.want, use)
		})
	}
}
