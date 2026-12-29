package extensions

import "embed"

// FS is the Chrome and Firefox extension source shipped inside the Rewind binary.
//
//go:embed chrome-extension-v3 firefox-extension
var FS embed.FS
