package httpapi

import (
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// inputSchema follows ordinary body field paths, including nested array
// indexes, and query parameters, a repeated one's with its index, e.g.
// "query.from[1]". Unsupported paths keep the existing correction instead
// of guessing a range.
func inputSchema(api huma.API, op *huma.Operation, location string) *huma.Schema {
	if name, query := strings.CutPrefix(location, "query."); query {
		return querySchema(api, op, name)
	}
	path, bodyField := strings.CutPrefix(location, "body.")
	if !bodyField || op.RequestBody == nil || op.RequestBody.Content["application/json"] == nil {
		return nil
	}

	schema := op.RequestBody.Content["application/json"].Schema
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '.' || r == '[' || r == ']' })
	for _, part := range parts {
		schema = plainSchema(api, schema)
		if schema == nil {
			return nil
		}
		if schema.Type == huma.TypeArray {
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 {
				return nil
			}
			schema = schema.Items
			continue
		}

		for name := range schema.Properties {
			if strings.ContainsAny(name, ".[]") {
				return nil
			}
		}
		schema = schema.Properties[part]
	}
	return plainSchema(api, schema)
}

// querySchema returns the schema of op's query parameter at path, its name,
// or a repeated parameter's name and index, e.g. "from[1]" for an item.
func querySchema(api huma.API, op *huma.Operation, path string) *huma.Schema {
	name, index, item := strings.Cut(path, "[")
	for _, param := range op.Parameters {
		if param.In != "query" || param.Name != name {
			continue
		}
		schema := plainSchema(api, param.Schema)
		if !item {
			return schema
		}
		if schema == nil || schema.Type != huma.TypeArray || !strings.HasSuffix(index, "]") {
			return nil
		}
		if n, err := strconv.Atoi(strings.TrimSuffix(index, "]")); err != nil || n < 0 {
			return nil
		}
		return plainSchema(api, schema.Items)
	}
	return nil
}

// plainSchema resolves a generated reference and excludes combined schemas.
// Reference chains and alternative rule sets need more context than we have.
func plainSchema(api huma.API, schema *huma.Schema) *huma.Schema {
	if schema != nil && schema.Ref != "" {
		schema = api.OpenAPI().Components.Schemas.SchemaFromRef(schema.Ref)
	}
	if schema == nil || schema.Ref != "" {
		return nil
	}
	if len(schema.OneOf) > 0 || len(schema.AnyOf) > 0 || len(schema.AllOf) > 0 || schema.Not != nil {
		return nil
	}
	return schema
}
