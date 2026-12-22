package httpx

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// FieldError describes one invalid input field. Field uses the JSON name so
// clients can attach the message to the right form control.
type FieldError = validation.FieldError

// Normalizer is implemented by request DTOs that clean their input (trim
// spaces, lowercase emails) before validation.
type Normalizer interface {
	Normalize()
}

// Validator validates request DTOs using `validate` struct tags.
// Business rules (uniqueness, ownership, stock) belong in services, not here.
type Validator struct {
	v *validator.Validate
}

// NewValidator creates a validator that reports JSON field names.
func NewValidator() *Validator {
	v := validator.New(validator.WithRequiredStructEnabled())
	v.RegisterTagNameFunc(func(f reflect.StructField) string {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			return ""
		}
		if name == "" {
			return f.Name
		}
		return name
	})
	return &Validator{v: v}
}

// Struct validates s and returns a 400 validation_failed AppError listing
// every invalid field, or nil.
func (val *Validator) Struct(s any) error {
	err := val.v.Struct(s)
	if err == nil {
		return nil
	}

	var verrs validator.ValidationErrors
	if !errors.As(err, &verrs) {
		return Internal(fmt.Errorf("validate: %w", err))
	}

	details := make([]FieldError, 0, len(verrs))
	for _, fe := range verrs {
		details = append(details, FieldError{
			Field:   fieldPath(fe),
			Rule:    fe.Tag(),
			Message: messageFor(fe),
		})
	}
	return NewError(http.StatusBadRequest, CodeValidation, "One or more fields are invalid.").WithDetails(details)
}

// BindJSON decodes the JSON body into dst and validates it.
func (val *Validator) BindJSON(c fiber.Ctx, dst any) error {
	if !strings.HasPrefix(strings.ToLower(c.Get(fiber.HeaderContentType)), fiber.MIMEApplicationJSON) {
		return NewError(http.StatusUnsupportedMediaType, CodeUnsupportedMedia, "Content-Type must be application/json.")
	}
	if err := c.Bind().WithoutAutoHandling().JSON(dst); err != nil {
		return BadRequest("The request body is not valid JSON.").WithCause(err)
	}
	if n, ok := dst.(Normalizer); ok {
		n.Normalize()
	}
	return val.Struct(dst)
}

// fieldPath strips the top-level struct name: "CreateShopRequest.address.pinCode" -> "address.pinCode".
func fieldPath(fe validator.FieldError) string {
	ns := fe.Namespace()
	if _, rest, ok := strings.Cut(ns, "."); ok {
		return rest
	}
	return fe.Field()
}

func messageFor(fe validator.FieldError) string {
	switch fe.Tag() {
	case "required", "required_if", "required_unless", "required_with", "required_without":
		return "This field is required."
	case "email":
		return "Must be a valid email address."
	case "min":
		if isStringish(fe.Kind()) {
			return fmt.Sprintf("Must be at least %s characters.", fe.Param())
		}
		return fmt.Sprintf("Must be at least %s.", fe.Param())
	case "max":
		if isStringish(fe.Kind()) {
			return fmt.Sprintf("Must be at most %s characters.", fe.Param())
		}
		return fmt.Sprintf("Must be at most %s.", fe.Param())
	case "len":
		return fmt.Sprintf("Must be exactly %s characters.", fe.Param())
	case "oneof":
		return fmt.Sprintf("Must be one of: %s.", strings.ReplaceAll(fe.Param(), " ", ", "))
	case "gt":
		return fmt.Sprintf("Must be greater than %s.", fe.Param())
	case "gte":
		return fmt.Sprintf("Must be greater than or equal to %s.", fe.Param())
	case "lt":
		return fmt.Sprintf("Must be less than %s.", fe.Param())
	case "lte":
		return fmt.Sprintf("Must be less than or equal to %s.", fe.Param())
	case "numeric", "number":
		return "Must be numeric."
	case "url", "http_url":
		return "Must be a valid URL."
	}
	return "Is invalid."
}

func isStringish(k reflect.Kind) bool {
	return k == reflect.String || k == reflect.Slice || k == reflect.Map || k == reflect.Array
}
