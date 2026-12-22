//go:build integration

package integration

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/mr-keshavraj/avenza-backend/api"
)

var routeParam = regexp.MustCompile(`:([A-Za-z0-9_]+)`)

// TestOpenAPIMatchesRoutes fails when a mounted route is missing from
// api/openapi.yaml or the spec documents an operation that is not mounted.
func TestOpenAPIMatchesRoutes(t *testing.T) {
	e := newEnv(t)

	const prefix = "/api/v1"
	mounted := map[string]bool{}
	for _, r := range e.app.HTTP.GetRoutes(true) {
		switch r.Method {
		case "GET", "POST", "PUT", "PATCH", "DELETE":
		default:
			continue
		}
		path, ok := strings.CutPrefix(r.Path, prefix)
		if !ok || strings.HasPrefix(path, "/docs") {
			continue // Swagger UI and the raw spec are not API operations
		}
		mounted[r.Method+" "+routeParam.ReplaceAllString(path, "{$1}")] = true
	}

	if len(mounted) < 15 {
		t.Fatalf("found only %d API routes; route discovery is broken", len(mounted))
	}

	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(api.OpenAPISpec, &doc); err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	documented := map[string]bool{}
	for path, ops := range doc.Paths {
		for method := range ops {
			switch method {
			case "get", "post", "put", "patch", "delete":
				documented[strings.ToUpper(method)+" "+path] = true
			}
		}
	}

	var missing, extra []string
	for op := range mounted {
		if !documented[op] {
			missing = append(missing, op)
		}
	}
	for op := range documented {
		if !mounted[op] {
			extra = append(extra, op)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("routes missing from api/openapi.yaml: %v", missing)
	}
	if len(extra) > 0 {
		t.Errorf("operations in api/openapi.yaml that are not mounted: %v", extra)
	}
}
