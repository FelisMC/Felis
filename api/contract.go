// Package contract carries the OpenAPI document of the platform's API.
package contract

import _ "embed"

//go:embed openapi.yaml
var OpenAPI []byte
