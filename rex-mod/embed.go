package rexmod

import _ "embed"

// TermctlRexLua holds the embedded Rex init.lua companion module for termctl / harness-ops.
//
//go:embed termctl.lua
var TermctlRexLua []byte
