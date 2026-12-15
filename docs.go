// Package bqui holds the user documentation that ships inside the app,
// for the Help menu (internal/help).
package bqui

import "embed"

// Docs are the user-facing pages the Help menu renders.
//
//go:embed docs/help.md docs/keybindings.md docs/vim.md docs/settings.md
var Docs embed.FS
