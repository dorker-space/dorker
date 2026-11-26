package models

// Optional distinguishes an omitted mutation field from an explicitly supplied
// value. T may itself be nullable, for example Optional[*string].
// Transport DTOs are responsible for setting Set; this is not a JSON patch format.
type Optional[T any] struct {
	Set   bool
	Value T
}
