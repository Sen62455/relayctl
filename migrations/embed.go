// Package migrations exposes the versioned SQL migrations embedded in RelayCtl.
package migrations

import "embed"

// FS contains every versioned SQL migration shipped with this build.
//
//go:embed *.sql
var FS embed.FS
