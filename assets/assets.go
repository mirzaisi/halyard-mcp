// Package assets holds Halyard's logo for the programs: logo.svg is the
// source, halyard.ico is the window's icon made from it.
//
// halyard.ico is generated, never edited by hand: `go test ./assets -update`
// draws logo.svg's three shapes at 16 to 256 pixels and writes the file; the
// same test without -update fails when the icon is not the logo.
package assets

import _ "embed"

// LogoSVG is assets/logo.svg.
//
//go:embed logo.svg
var LogoSVG []byte

// Icon is the window's icon: an ICO holding PNG images of the logo.
//
//go:embed halyard.ico
var Icon []byte
