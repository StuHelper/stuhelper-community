// Package contracts exposes the community OpenAPI document for host routing.
package contracts

import (
	"bytes"
	_ "embed"
)

//go:embed community.openapi.json
var document []byte

func OpenAPI() []byte { return bytes.Clone(document) }
