// SPDX-License-Identifier: Apache-2.0

// Package deploy embeds the Compose stack that zt quickstart and zt demo run,
// so neither needs a clone of this repository.
package deploy

import "embed"

// Compose holds docker-compose.yml and the Postgres init scripts it mounts.
//
//go:embed docker-compose.yml postgres/init
var Compose embed.FS
