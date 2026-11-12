// Package migrations embeds the plain-SQL migrations for golang-migrate.
package migrations

import "embed"

// FS holds NNNN_name.{up,down}.sql files.
//
//go:embed *.sql
var FS embed.FS
