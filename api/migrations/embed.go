// Package migrations embeds the versioned SQL files (NNN_name.sql) and repeatable files (R_name.sql).
package migrations

import "embed"

// FS holds every *.sql file in this directory.
//
//go:embed *.sql
var FS embed.FS
