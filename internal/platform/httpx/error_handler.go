package httpx

import (
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"go.uber.org/zap"
)

// NewErrorHandler returns the single place where errors become HTTP
// responses. Handlers return errors; they never write error bodies themselves.
func NewErrorHandler(log *zap.Logger) fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		appErr := toAppError(err)
		rid := requestid.FromContext(c)

		if appErr.Status >= http.StatusInternalServerError {
			log.Error("request failed",
				zap.String("requestId", rid),
				zap.String("method", c.Method()),
				zap.String("path", c.Path()),
				zap.Int("status", appErr.Status),
				zap.Error(err),
			)
		}

		return c.Status(appErr.Status).JSON(ErrorResponse{Error: ErrorBody{
			Code:      appErr.Code,
			Message:   appErr.Message,
			Details:   appErr.Details,
			RequestID: rid,
		}})
	}
}

// toAppError maps any error to a client-safe AppError. Unknown errors become
// a generic 500 so internal details are never leaked.
func toAppError(err error) *AppError {
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr
	}

	var fe *fiber.Error
	if errors.As(err, &fe) {
		return fromFiberError(fe)
	}

	return Internal(err)
}

// fromFiberError maps framework errors (unknown routes, body limit, etc.)
// onto our codes with our own messages; Fiber's messages can echo paths.
func fromFiberError(fe *fiber.Error) *AppError {
	switch fe.Code {
	case http.StatusBadRequest:
		return BadRequest("The request is malformed.")
	case http.StatusUnauthorized:
		return Unauthorized("Authentication is required.")
	case http.StatusForbidden:
		return Forbidden("You do not have permission to perform this action.")
	case http.StatusNotFound:
		return NotFound("The requested resource was not found.")
	case http.StatusMethodNotAllowed:
		return NewError(fe.Code, CodeMethodNotAllowed, "This method is not allowed for the requested resource.")
	case http.StatusRequestEntityTooLarge:
		return NewError(fe.Code, CodePayloadTooLarge, "The request body is too large.")
	case http.StatusUnsupportedMediaType:
		return NewError(fe.Code, CodeUnsupportedMedia, "The request content type is not supported.")
	case http.StatusUnprocessableEntity:
		return BadRequest("The request body could not be parsed.")
	case http.StatusTooManyRequests:
		return NewError(fe.Code, CodeRateLimited, "Too many requests. Please try again later.")
	case http.StatusServiceUnavailable:
		return NewError(fe.Code, CodeServiceUnavailable, "The service is temporarily unavailable.")
	}
	if fe.Code >= http.StatusInternalServerError {
		return Internal(fe)
	}
	return NewError(fe.Code, CodeBadRequest, "The request could not be processed.")
}
