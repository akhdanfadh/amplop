package httpapi

// Response is every success body, e.g. {"data": {"status": "ok"}}. Its
// name and T's name form the schema name, e.g. ResponseHealthStatus, so T
// must be a named type.
type Response[T any] struct {
	Data T `json:"data"`
}

// Output is what a handler returns; Huma writes Body as JSON.
type Output[T any] struct {
	Body Response[T]
}

// Data wraps data in the success body.
func Data[T any](data T) *Output[T] {
	return &Output[T]{Body: Response[T]{Data: data}}
}
