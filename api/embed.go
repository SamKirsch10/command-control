// Package api embeds the OpenAPI document so the server can serve it (API-2).
package api

import _ "embed"

// OpenAPIYAML is api/openapi.yaml.
//
//go:embed openapi.yaml
var OpenAPIYAML []byte
