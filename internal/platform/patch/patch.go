// Package patch provides a tri-state field for JSON PATCH bodies: absent
// (leave unchanged), null (clear) or a value (set). It holds no business
// logic; services decide what clearing means for each field.
package patch

import (
	"bytes"
	"encoding/json"
)

// Field is one optional PATCH input. The zero value is "absent".
type Field[T any] struct {
	// Set is true when the key was present in the JSON body (even as null).
	Set bool
	// Null is true when the key was present with the value null.
	Null bool
	// Value is the decoded value when Set && !Null.
	Value T
}

// UnmarshalJSON records presence, null or the value.
func (f *Field[T]) UnmarshalJSON(b []byte) error {
	f.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		f.Null = true
		var zero T
		f.Value = zero
		return nil
	}
	f.Null = false
	return json.Unmarshal(b, &f.Value)
}

// MarshalJSON writes null when absent or null, otherwise the value.
func (f Field[T]) MarshalJSON() ([]byte, error) {
	if !f.Set || f.Null {
		return []byte("null"), nil
	}
	return json.Marshal(f.Value)
}

// HasValue reports whether a non-null value was sent.
func (f Field[T]) HasValue() bool { return f.Set && !f.Null }

// Of returns a Field holding v (for tests and internal callers).
func Of[T any](v T) Field[T] { return Field[T]{Set: true, Value: v} }

// Null returns a Field that clears the value.
func Null[T any]() Field[T] { return Field[T]{Set: true, Null: true} }
