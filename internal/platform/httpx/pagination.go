package httpx

import (
	"net/http"
	"strconv"

	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// Pagination defaults (docs/API_CONVENTIONS.md).
const (
	DefaultPageSize = 20
	MaxPageSize     = 100
)

// Page is a parsed ?page&pageSize pair (1-based).
type Page struct {
	Page     int
	PageSize int
}

// Skip is the number of items before this page.
func (p Page) Skip() int64 { return int64(p.Page-1) * int64(p.PageSize) }

// Meta builds the response metadata for this page.
func (p Page) Meta(total int64) PageMeta {
	pages := 0
	if total > 0 {
		pages = int((total + int64(p.PageSize) - 1) / int64(p.PageSize))
	}
	return PageMeta{Page: p.Page, PageSize: p.PageSize, TotalItems: total, TotalPages: pages}
}

// ParsePage reads ?page (default 1) and ?pageSize (default 20, max 100).
// Invalid values give 400 validation_failed.
func ParsePage(c fiber.Ctx) (Page, error) {
	p := Page{Page: 1, PageSize: DefaultPageSize}
	verr := &validation.Error{}
	if raw := c.Query("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 1_000_000 {
			verr.Add("page", "min", "Must be a whole number of at least 1.")
		} else {
			p.Page = n
		}
	}
	if raw := c.Query("pageSize"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > MaxPageSize {
			verr.Add("pageSize", "max", "Must be a whole number from 1 to 100.")
		} else {
			p.PageSize = n
		}
	}
	if len(verr.Fields) > 0 {
		return Page{}, verr
	}
	return p, nil
}

// List writes a 200 list response with pagination metadata.
func List(c fiber.Ctx, data any, meta PageMeta) error {
	return JSON(c, http.StatusOK, data, meta)
}

// Accepted writes a 202 response.
func Accepted(c fiber.Ctx, data any) error {
	return JSON(c, http.StatusAccepted, data, nil)
}

// ListWithSummaryResponse is a list envelope with an extra top-level
// summary block (aggregates over every matching item, not just the page).
type ListWithSummaryResponse struct {
	Data    any      `json:"data"`
	Meta    PageMeta `json:"meta"`
	Summary any      `json:"summary"`
}

// ListWithSummary writes a 200 list response with pagination metadata and
// a summary block.
func ListWithSummary(c fiber.Ctx, data any, meta PageMeta, summary any) error {
	return c.Status(http.StatusOK).JSON(ListWithSummaryResponse{Data: data, Meta: meta, Summary: summary})
}
