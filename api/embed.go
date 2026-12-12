// Package api embeds the generated OpenAPI spec so the server can serve it.
package api

import _ "embed"

// OpenAPI is openapi.json, the spec make docs generates.
//
//go:embed openapi.json
var OpenAPI []byte
