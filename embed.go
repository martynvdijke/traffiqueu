package main

import "embed"

// embeddedStatic contains templates, styles, scripts and self-hosted vendor assets.
//
//go:embed static
var embeddedStatic embed.FS
