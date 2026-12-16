// Package api embeds the OpenAPI contract so the running server can serve
// exactly the spec it was built with.
package api

import _ "embed"

// OpenAPISpec is the OpenAPI 3.1 document for the AVENZA API.
//
//go:embed openapi.yaml
var OpenAPISpec []byte
