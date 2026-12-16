// Package deploy embeds the database migrations.
package deploy

import "embed"

// Migrations holds the goose migrations (migrations/*.sql).
//
//go:embed migrations/*.sql
var Migrations embed.FS
