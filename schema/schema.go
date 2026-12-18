// Package schema embute o JSON Schema do deployer.json.
package schema

import _ "embed"

// JSON é o conteúdo de deployer.schema.json.
//
//go:embed deployer.schema.json
var JSON []byte
