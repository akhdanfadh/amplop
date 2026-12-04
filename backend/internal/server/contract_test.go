package server_test

import (
	"maps"
	"mime"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// Every success answer with a JSON body is an object whose one property,
// data, is required. A body that is not JSON, e.g. a message's HTML, has
// no properties to hold.
func TestContractData(t *testing.T) {
	spec := servertest.Spec(t)

	bodies := 0
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			for status, response := range op.Responses.Map() {
				if !strings.HasPrefix(status, "2") {
					continue
				}
				require.NotNil(t, response.Value, "%s (%s %s) answers %s", op.OperationID, method, path, status)
				for name, media := range response.Value.Content {
					mediaType, _, err := mime.ParseMediaType(name)
					require.NoError(t, err, "%s (%s %s) answers %s as %q", op.OperationID, method, path, status, name)
					// JSON, or a type built on it (RFC 6839).
					if mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
						continue
					}
					bodies++
					require.NotNil(t, media.Schema, "%s (%s %s) answers %s with no schema", op.OperationID, method, path, status)
					schema := media.Schema.Value
					assert.Equal(t, []string{"data"}, slices.Sorted(maps.Keys(schema.Properties)),
						"%s (%s %s) answers %s with a body that is not data alone: return it with respondData", op.OperationID, method, path, status)
					assert.Equal(t, []string{"data"}, schema.Required,
						"%s (%s %s) answers %s with a body that does not require data: return it with respondData", op.OperationID, method, path, status)
				}
			}
		}
	}
	assert.NotZero(t, bodies, "the contract has no JSON success body: the test reads it wrongly")
}

// memberWords are the words amplop's contract and code call a member by.
var memberWords = []string{
	"member", "members", "user", "users", "owner", "owners",
	"admin", "admins", "administrator", "administrators",
}

// No operation outside member administration, the operations tagged
// Members, names a member in its input, and every Members operation is
// for administrators only.
//
// DESIGN: the contract cannot tell a member's ID from another number, so
// the test holds the names a client writes: a path's fixed segments, the
// parameters, and the body's properties at any depth. A member's ID sent
// under a name that does not say so, e.g. a path's bare {id} or a
// property ownedBy, passes. Each feature's own tests hold that a member
// reaches only their own data.
func TestContractMemberID(t *testing.T) {
	spec := servertest.Spec(t)

	named, fields := 0, 0
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			read := fieldNames(item, op)
			fields += len(read)
			var names []string
			for _, name := range slices.Concat(pathNames(path), read) {
				if slices.ContainsFunc(words(name), func(word string) bool { return slices.Contains(memberWords, word) }) {
					names = append(names, name)
				}
			}
			if !slices.Contains(op.Tags, "Members") {
				assert.Empty(t, names, "%s (%s %s) names a member in its input: take the member from the session", op.OperationID, method, path)
				continue
			}
			named += len(names)
			assert.Contains(t, servertest.ProblemTypes(op, http.StatusForbidden), "/api/v0/problems/forbidden",
				"%s (%s %s) is tagged Members and is not for administrators only", op.OperationID, method, path)
		}
	}
	assert.NotZero(t, named, "no operation tagged Members names a member: the test reads the contract wrongly")
	assert.NotZero(t, fields, "no operation has a parameter or a body property: the test reads the contract wrongly")
}

// pathNames returns the fixed segments of path, a path of the contract.
func pathNames(path string) []string {
	var names []string
	for segment := range strings.SplitSeq(path, "/") {
		if segment != "" && !strings.HasPrefix(segment, "{") {
			names = append(names, segment)
		}
	}
	return names
}

// fieldNames returns the names of op's parameters, item's included, and
// of its body's properties at any depth.
func fieldNames(item *openapi3.PathItem, op *openapi3.Operation) []string {
	var names []string
	for _, parameter := range slices.Concat(item.Parameters, op.Parameters) {
		names = append(names, parameter.Value.Name)
	}
	if op.RequestBody != nil {
		for _, media := range op.RequestBody.Value.Content {
			names = propertyNames(media.Schema, names, map[*openapi3.Schema]bool{})
		}
	}
	return names
}

// propertyNames adds the names of schema's properties, at any depth, to
// names. seen holds the schemas already read, so a schema that holds
// itself ends.
func propertyNames(ref *openapi3.SchemaRef, names []string, seen map[*openapi3.Schema]bool) []string {
	if ref == nil || ref.Value == nil || seen[ref.Value] {
		return names
	}
	schema := ref.Value
	seen[schema] = true
	for name, property := range schema.Properties {
		names = append(names, name)
		names = propertyNames(property, names, seen)
	}
	names = propertyNames(schema.Items, names, seen)
	names = propertyNames(schema.AdditionalProperties.Schema, names, seen)
	for _, part := range slices.Concat(schema.AllOf, schema.AnyOf, schema.OneOf) {
		names = propertyNames(part, names, seen)
	}
	return names
}

// words splits name into its words, in lower case, at each character that
// is no letter and before each capital that follows a small letter, e.g.
// memberId into member and id, and user_ids into user and ids.
func words(name string) []string {
	var split []string
	runes := []rune(name)
	start := 0
	end := func(i int) {
		if i > start {
			split = append(split, strings.ToLower(string(runes[start:i])))
		}
	}
	for i, r := range runes {
		switch {
		case !unicode.IsLetter(r):
			end(i)
			start = i + 1
		case i > start && unicode.IsUpper(r) && unicode.IsLower(runes[i-1]):
			end(i)
			start = i
		}
	}
	end(len(runes))
	return split
}

// [words] splits a name at its case changes and separators, and keeps a
// lower-case word whole, so the system email's username is no user.
func TestWords(t *testing.T) {
	for name, want := range map[string][]string{
		"memberId": {"member", "id"},
		"user_ids": {"user", "ids"},
		"ownerID":  {"owner", "id"},
		"username": {"username"},
	} {
		assert.Equal(t, want, words(name), name)
	}
}
