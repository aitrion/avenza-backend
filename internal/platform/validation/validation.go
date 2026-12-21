// Package validation carries field-level input errors from services to the
// HTTP layer without services importing any HTTP package. The central error
// handler turns *Error into a 400 validation_failed response.
package validation

import "strings"

// FieldError describes one invalid input field. Field uses the JSON name so
// clients can attach the message to the right form control.
type FieldError struct {
	Field   string `json:"field"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

// Error is a set of field errors found by business rules (for example a
// common password or an unparseable phone number).
type Error struct {
	Fields []FieldError
}

// Error implements the error interface. It lists field names only, never values.
func (e *Error) Error() string {
	names := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		names = append(names, f.Field+":"+f.Rule)
	}
	return "validation failed: " + strings.Join(names, ", ")
}

// Field returns an Error for a single field.
func Field(field, rule, message string) *Error {
	return &Error{Fields: []FieldError{{Field: field, Rule: rule, Message: message}}}
}

// Add appends a field error.
func (e *Error) Add(field, rule, message string) {
	e.Fields = append(e.Fields, FieldError{Field: field, Rule: rule, Message: message})
}

// OrNil returns e when it holds field errors, otherwise nil (an untyped
// nil, so callers can return it as an error safely).
func (e *Error) OrNil() error {
	if e == nil || len(e.Fields) == 0 {
		return nil
	}
	return e
}
