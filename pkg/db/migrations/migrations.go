// Package migrations embeds the numbered SQL migration files so that
// cmd/migrate and the server binary can run without a source checkout.
package migrations

import "embed"

// FS holds every migration file in this directory.
//
//go:embed *.sql
var FS embed.FS
