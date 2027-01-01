// Package locales puts the translation files inside the programs, so the
// daemon, halyard-mcp and the window's command line never read texts from
// disk. internal/i18n is the only reader; docs/LANGUAGES.md describes the
// files and node locales/check.js checks them.
package locales

import "embed"

// Go holds go/<code>.json (the texts of the daemon, the MCP tools, setup and
// doctor; one file per language, found by listing the folder) and
// critical.json (which texts must never be missing). go/keys.json is the old
// English-text-to-key table; the loader skips it.
//
//go:embed go/*.json critical.json
var Go embed.FS
