package herdrmod

import "embed"

// TermctlInboxFS holds the embedded termctl-inbox GPUI Herdr desktop mod files.
//
//go:embed termctl-inbox/*
var TermctlInboxFS embed.FS

// TermctlPaneFS holds the embedded termctl-pane header GPUI Herdr desktop mod files.
//
//go:embed termctl-pane/*
var TermctlPaneFS embed.FS
