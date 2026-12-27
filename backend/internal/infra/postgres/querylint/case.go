package main

import (
	"fmt"
	"slices"

	pg_query "github.com/pganalyze/pg_query_go/v6"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// caseUses holds the functions and operators that change or ignore case, by
// PostgreSQL's name for each, with the name a query writes
// (https://www.postgresql.org/docs/18/functions-string.html and
// https://www.postgresql.org/docs/18/functions-matching.html).
var caseUses = map[string]string{
	"lower": "lower", "upper": "upper", "initcap": "initcap", "casefold": "casefold",
	"~~*": "ILIKE", "!~~*": "NOT ILIKE", "~*": "~*", "!~*": "!~*",
}

// caseProblem says what is wrong with SQL that changes or ignores case by
// the database's locale, and what to do instead, or returns "" when tree
// holds none.
func caseProblem(tree *pg_query.ParseResult) string {
	use := caseWithoutCollation(tree)
	if use == "" {
		return ""
	}
	return fmt.Sprintf(`uses %s without a collation, so it follows the database's locale: in one it turns É into é, in another I into ı. Name one, e.g. lower(email COLLATE "C"), which changes only A to Z, as emailaddress.Parse does.`, use)
}

// caseWithoutCollation returns one function or operator in tree that changes
// or ignores case and none of whose operands names a collation, e.g. lower,
// or "" when there is none. An operand that names one decides for the others
// (https://www.postgresql.org/docs/18/collation.html, 23.2.1).
//
// It does not see a regular expression's own i flag, as an argument or as
// (?i), the type citext, text search, a function's body in a string, SQL
// written in Go, or a migration's Down part, which [lint] does not give it.
// It also returns lower or upper of a range, which gives a bound and has no
// collation; no query has one.
func caseWithoutCollation(tree *pg_query.ParseResult) string {
	var found string
	walk(tree.ProtoReflect(), func(m protoreflect.Message) {
		var names, operands []*pg_query.Node
		switch node := m.Interface().(type) {
		case *pg_query.FuncCall:
			names, operands = node.GetFuncname(), node.GetArgs()
		case *pg_query.A_Expr:
			names, operands = node.GetName(), []*pg_query.Node{node.GetLexpr(), node.GetRexpr()}
		case *pg_query.SubLink: // an operator before a subquery, e.g. ILIKE ANY (SELECT ...)
			names, operands = node.GetOperName(), []*pg_query.Node{node.GetTestexpr()}
		}
		if use := caseUses[lastName(names)]; use != "" && !slices.ContainsFunc(operands, namesCollation) {
			found = use
		}
	})
	return found
}

// namesCollation reports whether operand carries a COLLATE of its own, other
// than "default", which is the database's.
func namesCollation(operand *pg_query.Node) bool {
	name := lastName(operand.GetCollateClause().GetCollname())
	return name != "" && name != "default"
}

// lastName returns the last part of a name that may hold a schema, e.g.
// lower for pg_catalog.lower, or "" for none.
func lastName(parts []*pg_query.Node) string {
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1].GetString_().GetSval()
}
