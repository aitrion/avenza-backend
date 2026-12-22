package api

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func loadSpec(t *testing.T) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal(OpenAPISpec, &doc); err != nil {
		t.Fatalf("openapi.yaml does not parse: %v", err)
	}
	return doc
}

var httpMethods = map[string]bool{"get": true, "post": true, "put": true, "patch": true, "delete": true}

// TestSpecOperations checks that every operation is complete enough for
// client generation and documents its authorisation.
func TestSpecOperations(t *testing.T) {
	doc := loadSpec(t)
	paths, ok := doc["paths"].(map[string]any)
	if !ok || len(paths) == 0 {
		t.Fatal("spec has no paths")
	}
	seen := map[string]string{}
	for path, item := range paths {
		ops, _ := item.(map[string]any)
		for method, raw := range ops {
			if !httpMethods[method] {
				continue
			}
			op, _ := raw.(map[string]any)
			where := strings.ToUpper(method) + " " + path
			id, _ := op["operationId"].(string)
			if id == "" {
				t.Errorf("%s: missing operationId", where)
			} else if prev, dup := seen[id]; dup {
				t.Errorf("%s: operationId %q already used by %s", where, id, prev)
			}
			seen[id] = where
			switch op["x-auth"] {
			case "public", "optional", "user", "super_admin":
			default:
				t.Errorf("%s: x-auth must be public, optional, user or super_admin, got %v", where, op["x-auth"])
			}
			if _, ok := op["x-permission"]; !ok {
				t.Errorf("%s: missing x-permission (use null when not shop-scoped)", where)
			}
			if op["x-auth"] == "user" || op["x-auth"] == "super_admin" {
				if _, ok := op["security"]; !ok {
					t.Errorf("%s: authenticated operation without security", where)
				}
			}
			if resp, _ := op["responses"].(map[string]any); len(resp) == 0 {
				t.Errorf("%s: no responses", where)
			}
		}
	}
}

// TestSpecRefsResolve checks every local $ref points at an existing node.
func TestSpecRefsResolve(t *testing.T) {
	doc := loadSpec(t)
	var walk func(node any)
	walk = func(node any) {
		switch v := node.(type) {
		case map[string]any:
			for k, child := range v {
				if k == "$ref" {
					ref, _ := child.(string)
					if !resolves(doc, ref) {
						t.Errorf("unresolved $ref %q", ref)
					}
					continue
				}
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(doc)
}

func resolves(doc map[string]any, ref string) bool {
	path, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return false
	}
	var node any = doc
	for _, part := range strings.Split(path, "/") {
		m, ok := node.(map[string]any)
		if !ok {
			return false
		}
		if node, ok = m[part]; !ok {
			return false
		}
	}
	return true
}
