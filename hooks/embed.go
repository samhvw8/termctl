package hooks

import _ "embed"

// TermctlHooksJSON holds the embedded Claude/hordo hooks.json template for harness-ops.
//
//go:embed termctl/hooks.json
var TermctlHooksJSON []byte
