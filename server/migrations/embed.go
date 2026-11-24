// SPDX-License-Identifier: Apache-2.0

// Package migrations embeds the coordinator's goose SQL migrations.
package migrations

import "embed"

// FS holds every migration file. store.Migrate applies them in order.
//
//go:embed *.sql
var FS embed.FS
