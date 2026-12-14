package keepalivedpanel

import "embed"

// WebAssets embeds the static Web UI files into the binary.
//
//go:embed all:web
var WebAssets embed.FS
