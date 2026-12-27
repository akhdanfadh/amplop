// Querylint checks which query file may write or name which table. Each
// table and view has one owner, the query file that writes it, listed in
// rules.go; a query may write only what its own file owns, and name only
// its own area's relations and the views another area offers. It also
// refuses SQL, in queries and migrations, that changes or ignores case
// without a collation. It reads the SQL with PostgreSQL's own parser, the
// one SQLC generates from, and prints each break with what to do instead.
// It sees a table only where the SQL names it, not inside a string, e.g.
// one passed to table_to_xml or run by a DO block: it guards against a
// mistake, not a query written to get past it. Run it from backend/:
//
//	go run ./internal/infra/postgres/querylint
//
// It exits 1 when it finds a break.
package main

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"sort"
	"strings"

	pg_query "github.com/pganalyze/pg_query_go/v6"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// migrations is the folder of the migrations, relative to backend/.
const migrations = "internal/infra/postgres/migrations"

// rules says what each query file may touch.
type rules struct {
	// owners maps each table and view, named as [fullName] names it, to the
	// query file that writes it, relative to backend/, or to a query folder
	// for a view no file writes.
	owners map[string]string
	// settingsTables and contentTables are named only by their owner's
	// file.
	settingsTables, contentTables []string
}

func main() {
	backend := os.DirFS(".")
	migrationFiles, err := fs.Sub(backend, migrations)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	problems := lint(migrationFiles, backend, tableRules)
	for _, problem := range problems {
		fmt.Fprintln(os.Stderr, problem)
	}
	if len(problems) > 0 {
		os.Exit(1)
	}
}

// lint returns a line for each break of r: of migrationFiles, the folder
// of Goose migrations, each table or view an Up part leaves with no owner,
// and each owner of a relation none leaves; of backend, each query in a
// .sql file in a queries/ folder that breaks r; and of both, in an Up part
// or a query, SQL that changes or ignores case by the database's locale.
//
// When an Up part names something under the schema public, it returns only
// a line for each such name in each file: what the migrations leave is
// clear only once each relation has one name.
func lint(migrationFiles, backend fs.FS, r rules) []string {
	var problems []string
	ups, err := upParts(migrationFiles)
	if err != nil {
		return []string{err.Error()}
	}
	for _, up := range ups {
		// An operator's search path may put amplop's tables in another schema,
		// and an owner named public.x would hide a query's bare x from the
		// area rule.
		for _, name := range publicNames(up) {
			problems = append(problems, fmt.Sprintf("%s/%s: public.%s: write it without its schema, as %s.", migrations, up.file, name, name))
		}
	}
	if len(problems) > 0 {
		return problems
	}

	created := createdRelations(ups)
	for _, relation := range created {
		if _, ok := r.owners[relation]; !ok {
			problems = append(problems, fmt.Sprintf("%s: %s has no owner: add it to owners in querylint's rules.go, with the one query file that writes it. If it holds a message's text or bytes, add it to contentTables too. If its rows end by themselves, it may belong in the schema transient: the comment above CREATE SCHEMA transient says when.", migrations, relation))
		}
	}
	for _, relation := range keys(r.owners) {
		if !slices.Contains(created, relation) {
			problems = append(problems, fmt.Sprintf("querylint's rules.go: %s is in owners, but no migration leaves it: remove it, or give it the name the migrations left.", relation))
		}
	}

	for _, up := range ups {
		if problem := caseProblem(up.tree); problem != "" {
			problems = append(problems, fmt.Sprintf("%s/%s: %s", migrations, up.file, problem))
		}
	}

	files, err := queryFiles(backend)
	if err != nil {
		return append(problems, err.Error())
	}
	for _, file := range files {
		data, err := fs.ReadFile(backend, file)
		if err != nil {
			return append(problems, err.Error())
		}
		// Each query starts at its "-- name:" line. SQLC also reads
		// "/* name: */", which this split misses, so other SQL fails.
		chunks := strings.Split("\n"+string(data), "\n-- name: ")
		if count, err := statements(chunks[0]); err != nil || count > 0 {
			problems = append(problems, fmt.Sprintf("%s: SQL before the first query's \"-- name:\" line: start each query with a \"-- name:\" line, the form querylint reads.", file))
		}
		for _, chunk := range chunks[1:] {
			fields := strings.Fields(chunk)
			if len(fields) == 0 {
				problems = append(problems, fmt.Sprintf("%s: a \"-- name:\" line names no query: give it the query's name.", file))
				continue
			}
			query := fields[0]
			sql := chunk[strings.Index(chunk, "\n")+1:]
			if count, err := statements(sql); err == nil && count != 1 {
				problems = append(problems, fmt.Sprintf("%s: %s holds %d statements: give each query its own \"-- name:\" line, the form querylint reads.", file, query, count))
				continue
			}
			tree, err := pg_query.Parse(sql)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %s: parse: %v", file, query, err))
				continue
			}
			if problem := caseProblem(tree); problem != "" {
				problems = append(problems, fmt.Sprintf("%s: %s %s", file, query, problem))
			}
			written, named := relations(tree)
			for _, f := range findings(r, file, written, named) {
				problems = append(problems, fmt.Sprintf("%s: %s %s", file, query, f))
			}
		}
	}
	return problems
}

// findings returns the breaks of a query in file that writes the
// relations written and names those in named, each saying what to do
// instead.
func findings(r rules, file string, written, named []string) []string {
	var found []string
	for _, relation := range named {
		owner, ok := r.owners[relation]
		writes := slices.Contains(written, relation)
		switch {
		case !ok && strings.Contains(relation, "."):
			found = append(found, fmt.Sprintf("names %s: %s", relation, r.rightName(relation)))
		case !ok && writes:
			found = append(found, fmt.Sprintf("writes %s, which has no owner: add it to owners in querylint's rules.go, with the one query file that writes it. If it holds a message's text or bytes, add it to contentTables too.", relation))
		case !ok:
			// A common table expression or a locking clause's alias: every
			// table and view of the schema has an owner.
		case area(owner) == "infra" && area(file) != "infra" && writes:
			found = append(found, fmt.Sprintf("writes %s, which the database kit owns: use its functions instead, postgres.InsertAuditEvent or the package attemptstore.", relation))
		case area(owner) == "infra" && area(file) != "infra":
			found = append(found, fmt.Sprintf("names %s, which the database kit owns: add the query to %s and call it through the kit.", relation, owner))
		case writes && isFolder(owner):
			found = append(found, fmt.Sprintf("writes %s, a view nothing writes: write the table under it through the query file that owns that table.", relation))
		case area(owner) != area(file) && !isFolder(owner):
			found = append(found, fmt.Sprintf("%s %s, which belongs to %s: a query names only its own area's tables and the views another area offers, e.g. members; reach %s through an interface its feature declares, or a view of it.", verb(writes), relation, area(owner), area(owner)))
		case writes && owner != file:
			found = append(found, fmt.Sprintf("writes %s, which %s owns: move the write to %s and call it through the database package.", relation, owner, path.Base(owner)))
		case owner != file && slices.Contains(r.settingsTables, relation):
			found = append(found, fmt.Sprintf("names %s, a settings table only %s names: move the query there and call it through the database package.", relation, owner))
		case owner != file && slices.Contains(r.contentTables, relation):
			found = append(found, fmt.Sprintf("names %s, which holds message content only %s names: move the query there and call it through the database package.", relation, owner))
		}
	}
	return found
}

// verb words whether a query writes a relation or only names it.
func verb(writes bool) string {
	if writes {
		return "writes"
	}
	return "names"
}

// area returns the area of a path relative to backend/, the folder under
// internal/: identity, mail, or infra for the database kit.
func area(file string) string {
	parts := strings.Split(file, "/")
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// isFolder reports whether owner is a query folder rather than a file: the
// relation is a view no file writes.
func isFolder(owner string) bool {
	return strings.HasSuffix(owner, "/")
}

// queryFiles returns the .sql files in a folder named queries under
// internal/ in backend, sorted.
func queryFiles(backend fs.FS) ([]string, error) {
	var files []string
	err := fs.WalkDir(backend, "internal", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && path.Ext(name) == ".sql" && path.Base(path.Dir(name)) == "queries" {
			files = append(files, name)
		}
		return nil
	})
	if err == nil && len(files) == 0 {
		err = fmt.Errorf("no query files under %s", "internal")
	}
	return files, err
}

// parsedUp is the Up part of one migration file.
type parsedUp struct {
	file   string // its name, e.g. 00002_create_accounts.sql
	sql    string
	tokens []*pg_query.ScanToken // the words of sql, each as its place there
	tree   *pg_query.ParseResult
}

// upParts returns the Up part of each migration in dir, in the order Goose
// applies them. It returns an error if dir has none, or one cannot be read
// or parsed.
func upParts(dir fs.FS) ([]parsedUp, error) {
	names, err := fs.Glob(dir, "*.sql")
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%s: no migrations", migrations)
	}
	sort.Strings(names)
	var ups []parsedUp
	for _, name := range names {
		data, err := fs.ReadFile(dir, name)
		if err != nil {
			return nil, err
		}
		sql := upPart(string(data))
		tree, parseErr := pg_query.Parse(sql)
		scan, scanErr := pg_query.Scan(sql)
		if err := cmp.Or(parseErr, scanErr); err != nil {
			return nil, fmt.Errorf("%s/%s: parse: %w", migrations, name, err)
		}
		ups = append(ups, parsedUp{file: name, sql: sql, tokens: scan.GetTokens(), tree: tree})
	}
	return ups, nil
}

// createdRelations returns the tables and views ups leave behind, named as
// [fullName] names them and sorted, following each create, rename and drop.
// It takes public.x and x for two relations, so ups must have no name that
// [publicNames] finds. It does not follow ALTER TABLE ... SET SCHEMA,
// which only a major release may use: the change that does must teach it
// that.
func createdRelations(ups []parsedUp) []string {
	created := map[string]bool{}
	for _, up := range ups {
		for _, raw := range up.tree.GetStmts() {
			switch stmt := raw.GetStmt().GetNode().(type) {
			case *pg_query.Node_CreateStmt:
				created[fullName(stmt.CreateStmt.GetRelation())] = true
			case *pg_query.Node_CreateTableAsStmt:
				created[fullName(stmt.CreateTableAsStmt.GetInto().GetRel())] = true
			case *pg_query.Node_ViewStmt:
				created[fullName(stmt.ViewStmt.GetView())] = true
			case *pg_query.Node_RenameStmt:
				switch stmt.RenameStmt.GetRenameType() {
				case pg_query.ObjectType_OBJECT_TABLE, pg_query.ObjectType_OBJECT_VIEW, pg_query.ObjectType_OBJECT_MATVIEW:
					old := stmt.RenameStmt.GetRelation()
					delete(created, fullName(old))
					created[fullName(&pg_query.RangeVar{Schemaname: old.GetSchemaname(), Relname: stmt.RenameStmt.GetNewname()})] = true
				}
			case *pg_query.Node_DropStmt:
				switch stmt.DropStmt.GetRemoveType() {
				case pg_query.ObjectType_OBJECT_TABLE, pg_query.ObjectType_OBJECT_VIEW, pg_query.ObjectType_OBJECT_MATVIEW:
				default:
					continue
				}
				for _, object := range stmt.DropStmt.GetObjects() {
					var name []string // its schema when the SQL names one, then its own
					for _, item := range object.GetList().GetItems() {
						name = append(name, item.GetString_().GetSval())
					}
					delete(created, strings.Join(name, "."))
				}
			}
		}
	}
	return keys(created)
}

// publicNames returns what up names under the schema public, without the
// schema, each as the SQL writes it, sorted, and listed once. It finds the
// word public, unquoted in any case or quoted in lower case, with a dot
// after it, in any statement. It does not see one inside a string, e.g. a
// function's body.
func publicNames(up parsedUp) []string {
	// It reads words, not the tree: the tree keeps a name in another place for
	// each kind of statement, so a kind nobody thought of would pass.
	var words []string
	for _, token := range up.tokens {
		switch token.GetToken() {
		case pg_query.Token_SQL_COMMENT, pg_query.Token_C_COMMENT:
		default:
			words = append(words, up.sql[token.GetStart():token.GetEnd()])
		}
	}

	found := map[string]bool{}
	for i := range len(words) - 2 {
		// PostgreSQL reads an unquoted name in lower case, and a quoted one as
		// it is written (https://www.postgresql.org/docs/18/sql-syntax-lexical.html#SQL-SYNTAX-IDENTIFIERS).
		isPublic := strings.EqualFold(words[i], "public") || words[i] == `"public"`
		if isPublic && words[i+1] == "." {
			found[words[i+2]] = true
		}
	}
	return keys(found)
}

// rightName says how to write relation, which SQL names with a schema that
// no owner's name has, e.g. public.users or public.sessions.
func (r rules) rightName(relation string) string {
	bare := relation[strings.LastIndex(relation, ".")+1:]
	if _, ok := r.owners[bare]; ok {
		return fmt.Sprintf("write it without its schema, as %s.", bare)
	}
	if _, ok := r.owners["transient."+bare]; ok {
		return fmt.Sprintf("write it with the schema its migration gives it, as transient.%s.", bare)
	}
	return "add it to owners in querylint's rules.go if a migration makes it."
}

// fullName returns a relation's name as SQL gives it, with its schema when
// it names one, e.g. transient.sessions.
func fullName(relation *pg_query.RangeVar) string {
	if schema := relation.GetSchemaname(); schema != "" {
		return schema + "." + relation.GetRelname()
	}
	return relation.GetRelname()
}

// upPart returns the Up part of a Goose migration: what comes before its
// "-- +goose Down" line.
func upPart(migration string) string {
	up, _, _ := strings.Cut(migration, "\n-- +goose Down")
	return up
}

// statements returns how many statements sql holds, comments aside.
func statements(sql string) (int, error) {
	tree, err := pg_query.Parse(sql)
	if err != nil {
		return 0, err
	}
	return len(tree.GetStmts()), nil
}

// relations returns the relations tree writes and the ones it names, each
// named as [fullName] names it, sorted, and listed once; a written relation
// is also named. A lock, e.g. FOR UPDATE or LOCK TABLE, names a relation
// and does not write it.
func relations(tree *pg_query.ParseResult) (written, named []string) {
	w, n := map[string]bool{}, map[string]bool{}
	walk(tree.ProtoReflect(), func(m protoreflect.Message) {
		switch node := m.Interface().(type) {
		case *pg_query.InsertStmt:
			w[fullName(node.GetRelation())] = true
		case *pg_query.UpdateStmt:
			w[fullName(node.GetRelation())] = true
		case *pg_query.DeleteStmt:
			w[fullName(node.GetRelation())] = true
		case *pg_query.MergeStmt:
			w[fullName(node.GetRelation())] = true
		case *pg_query.TruncateStmt:
			for _, relation := range node.GetRelations() {
				w[fullName(relation.GetRangeVar())] = true
			}
		case *pg_query.RangeVar:
			n[fullName(node)] = true
		}
	})
	return keys(w), keys(n)
}

// keys returns set's keys, sorted.
func keys[V any](set map[string]V) []string {
	list := make([]string, 0, len(set))
	for key := range set {
		list = append(list, key)
	}
	sort.Strings(list)
	return list
}

// walk calls visit for m and every message below it.
func walk(m protoreflect.Message, visit func(protoreflect.Message)) {
	visit(m)
	m.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		switch {
		case field.Kind() != protoreflect.MessageKind || field.IsMap():
		case field.IsList():
			for i := range value.List().Len() {
				walk(value.List().Get(i).Message(), visit)
			}
		default:
			walk(value.Message(), visit)
		}
		return true
	})
}
