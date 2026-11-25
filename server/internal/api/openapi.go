// SPDX-License-Identifier: Apache-2.0

package api

import _ "embed"

// Spec is the OpenAPI 3.1 description of the routes in routes.go.
//
//go:embed openapi.yaml
var Spec []byte
