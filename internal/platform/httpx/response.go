package httpx

import (
	"net/http"

	"github.com/gofiber/fiber/v3"
)

// SuccessResponse is the envelope for every successful response.
type SuccessResponse struct {
	Data any `json:"data"`
	Meta any `json:"meta,omitempty"`
}

// ErrorResponse is the envelope for every error response.
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
}

// ErrorBody describes an error to API clients.
type ErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Details   any    `json:"details,omitempty"`
	RequestID string `json:"requestId,omitempty"`
}

// PageMeta is the pagination metadata for list endpoints.
type PageMeta struct {
	Page       int   `json:"page"`
	PageSize   int   `json:"pageSize"`
	TotalItems int64 `json:"totalItems"`
	TotalPages int   `json:"totalPages"`
}

// JSON writes data in the success envelope with the given status.
func JSON(c fiber.Ctx, status int, data, meta any) error {
	return c.Status(status).JSON(SuccessResponse{Data: data, Meta: meta})
}

// OK writes a 200 response.
func OK(c fiber.Ctx, data any) error {
	return JSON(c, http.StatusOK, data, nil)
}

// Created writes a 201 response.
func Created(c fiber.Ctx, data any) error {
	return JSON(c, http.StatusCreated, data, nil)
}

// NoContent writes a 204 response with no body.
func NoContent(c fiber.Ctx) error {
	return c.SendStatus(http.StatusNoContent)
}
