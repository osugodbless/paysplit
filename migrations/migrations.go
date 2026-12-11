// Package migrations embeds PaySplit's SQL schema migrations, which the API
// applies on boot (see internal/app). Read README.md before adding one.
package migrations

import "embed"

// FS holds every file in this directory. The migrator reads only
// NNNN_name.up.sql and NNNN_name.down.sql and ignores the rest, so this
// still compiles and boots before the first migration exists.
//
//go:embed *
var FS embed.FS
