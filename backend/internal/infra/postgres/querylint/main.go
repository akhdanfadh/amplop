// Querylint checks which query file may write or name which table. Each
// table and view has one owner, the query file that writes it, listed in
// rules.go; a query may write only what its own file owns, and name only
// its own area's relations and the views another area offers. It reads
// the SQL with PostgreSQL's own parser, the one SQLC generates from, and
// prints each break with what to do instead. It sees a table only where
// the SQL names it, not inside a string, e.g. one passed to table_to_xml
// or run by a DO block: it guards against a mistake, not a query written
// to get past it. Run it from backend/:
//
//	go run ./internal/infra/postgres/querylint
//
// It exits 1 when it finds a break.
package main

import (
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
	// owners maps each table and view to the query file that writes it,
	// relative to backend/, or to a query folder for a view no file
	// writes.
	owners map[string]string
	// settingsTables and contentTables are named only by their owner's
	// file.
	settingsTables, contentTables []string
	// exceptions are the findings a query is allowed.
	exceptions []exception
}

// exception allows one finding, worded as [finding.short] is, to one
// query of one file.
type exception struct {
	file, query, finding string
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
// .sql file in a queries/ folder that breaks r; and each exception no
// query needs.
func lint(migrationFiles, backend fs.FS, r rules) []string {
	var problems []string
	created, err := createdRelations(migrationFiles)
	if err != nil {
		return []string{err.Error()}
	}
	for _, relation := range created {
		if _, ok := r.owners[relation]; !ok {
			problems = append(problems, fmt.Sprintf("%s: %s has no owner: add it to owners in querylint's rules.go, with the one query file that writes it. If it holds a message's text or bytes, add it to contentTables too.", migrations, relation))
		}
	}
	for _, relation := range keys(r.owners) {
		if !slices.Contains(created, relation) {
			problems = append(problems, fmt.Sprintf("querylint's rules.go: %s is in owners, but no migration leaves it: remove it, or give it the name the migrations left.", relation))
		}
	}

	files, err := queryFiles(backend)
	if err != nil {
		return append(problems, err.Error())
	}
	used := map[exception]bool{}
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
			written, named, err := relations(sql)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %s: %v", file, query, err))
				continue
			}
			for _, f := range findings(r, file, written, named) {
				if allowed := (exception{file, query, f.short}); slices.Contains(r.exceptions, allowed) {
					used[allowed] = true
					continue
				}
				problems = append(problems, fmt.Sprintf("%s: %s %s", file, query, f.message))
			}
		}
	}
	for _, allowed := range r.exceptions {
		if !used[allowed] {
			problems = append(problems, fmt.Sprintf("querylint's rules.go: the exception %q of %s in %s is no longer needed: remove it from exceptions.", allowed.finding, allowed.query, allowed.file))
		}
	}
	return problems
}

// finding is one break of a query: short is how an exception names it,
// message says what to do instead.
type finding struct {
	short, message string
}

// findings returns the breaks of a query in file that writes the
// relations written and names those in named.
func findings(r rules, file string, written, named []string) []finding {
	var found []finding
	for _, relation := range named {
		owner, ok := r.owners[relation]
		writes := slices.Contains(written, relation)
		short := "names " + relation
		if writes {
			short = "writes " + relation
		}
		switch {
		case !ok && writes:
			found = append(found, finding{short, fmt.Sprintf("writes %s, which has no owner: add it to owners in querylint's rules.go, with the one query file that writes it. If it holds a message's text or bytes, add it to contentTables too.", relation)})
		case !ok:
			// A common table expression or a locking clause's alias: every
			// table and view of the schema has an owner.
		case area(owner) == "infra" && area(file) != "infra" && writes:
			found = append(found, finding{short, fmt.Sprintf("writes %s, which the database kit owns: record an audit event with the kit's InsertAuditEvent instead.", relation)})
		case area(owner) == "infra" && area(file) != "infra":
			found = append(found, finding{short, fmt.Sprintf("names %s, which the database kit owns: add the query to %s and call it through the kit.", relation, owner)})
		case writes && isFolder(owner):
			found = append(found, finding{short, fmt.Sprintf("writes %s, a view nothing writes: write the table under it through the query file that owns that table.", relation)})
		case area(owner) != area(file) && !isFolder(owner):
			found = append(found, finding{short, fmt.Sprintf("%s %s, which belongs to %s: a query names only its own area's tables and the views another area offers, e.g. members; reach %s through an interface its feature declares, or a view of it.", verb(writes), relation, area(owner), area(owner))})
		case writes && owner != file:
			found = append(found, finding{short, fmt.Sprintf("writes %s, which %s owns: move the write to %s and call it through the database package.", relation, owner, path.Base(owner))})
		case owner != file && slices.Contains(r.settingsTables, relation):
			found = append(found, finding{short, fmt.Sprintf("names %s, a settings table only %s names: move the query there and call it through the database package.", relation, owner)})
		case owner != file && slices.Contains(r.contentTables, relation):
			found = append(found, finding{short, fmt.Sprintf("names %s, which holds message content only %s names: move the query there and call it through the database package.", relation, owner)})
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

// createdRelations returns the tables and views the Up parts of the
// migrations in dir leave behind, sorted, following each create, rename
// and drop.
func createdRelations(dir fs.FS) ([]string, error) {
	names, err := fs.Glob(dir, "*.sql")
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%s: no migrations", migrations)
	}
	sort.Strings(names)
	created := map[string]bool{}
	for _, name := range names {
		data, err := fs.ReadFile(dir, name)
		if err != nil {
			return nil, err
		}
		tree, err := pg_query.Parse(upPart(string(data)))
		if err != nil {
			return nil, fmt.Errorf("%s/%s: parse: %w", migrations, name, err)
		}
		for _, raw := range tree.GetStmts() {
			switch stmt := raw.GetStmt().GetNode().(type) {
			case *pg_query.Node_CreateStmt:
				created[stmt.CreateStmt.GetRelation().GetRelname()] = true
			case *pg_query.Node_CreateTableAsStmt:
				created[stmt.CreateTableAsStmt.GetInto().GetRel().GetRelname()] = true
			case *pg_query.Node_ViewStmt:
				created[stmt.ViewStmt.GetView().GetRelname()] = true
			case *pg_query.Node_RenameStmt:
				switch stmt.RenameStmt.GetRenameType() {
				case pg_query.ObjectType_OBJECT_TABLE, pg_query.ObjectType_OBJECT_VIEW, pg_query.ObjectType_OBJECT_MATVIEW:
					delete(created, stmt.RenameStmt.GetRelation().GetRelname())
					created[stmt.RenameStmt.GetNewname()] = true
				}
			case *pg_query.Node_DropStmt:
				switch stmt.DropStmt.GetRemoveType() {
				case pg_query.ObjectType_OBJECT_TABLE, pg_query.ObjectType_OBJECT_VIEW, pg_query.ObjectType_OBJECT_MATVIEW:
				default:
					continue
				}
				for _, object := range stmt.DropStmt.GetObjects() {
					items := object.GetList().GetItems()
					if len(items) > 0 {
						delete(created, items[len(items)-1].GetString_().GetSval())
					}
				}
			}
		}
	}
	return keys(created), nil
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

// relations returns the relations sql writes and the ones it names, each
// sorted and listed once; a written relation is also named. A lock, e.g.
// FOR UPDATE or LOCK TABLE, names a relation and does not write it.
func relations(sql string) (written, named []string, err error) {
	tree, err := pg_query.Parse(sql)
	if err != nil {
		return nil, nil, fmt.Errorf("parse: %w", err)
	}
	w, n := map[string]bool{}, map[string]bool{}
	walk(tree.ProtoReflect(), func(m protoreflect.Message) {
		switch node := m.Interface().(type) {
		case *pg_query.InsertStmt:
			w[node.GetRelation().GetRelname()] = true
		case *pg_query.UpdateStmt:
			w[node.GetRelation().GetRelname()] = true
		case *pg_query.DeleteStmt:
			w[node.GetRelation().GetRelname()] = true
		case *pg_query.MergeStmt:
			w[node.GetRelation().GetRelname()] = true
		case *pg_query.TruncateStmt:
			for _, relation := range node.GetRelations() {
				w[relation.GetRangeVar().GetRelname()] = true
			}
		case *pg_query.RangeVar:
			n[node.GetRelname()] = true
		}
	})
	return keys(w), keys(n), nil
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
